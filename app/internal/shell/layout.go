package shell

import (
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	topBarHeight = 46
	railWidth    = 204
	statusBarH   = 26
)

func onClick(ok bool, fn func()) {
	if ok {
		fn()
	}
}

// View renders the declarative GPU shell, active vertical module, and unified overlay stack.
func (a *App) View(c *ui.Context) {
	a.hidden.Store(c.WindowHidden())
	c.SetZoom(a.cfg.EffectiveUIScaleFactor())
	p := uikit.PaletteForOptions(a.cfg.NormalizedThemePreset(), a.EffectiveDark(c.Theme().Dark), a.cfg.EffectiveThemeBrightness())
	p.FontScale, p.FontWeight = a.cfg.EffectiveFontScale(), a.cfg.EffectiveFontWeight()
	p.MonoFont, p.MonoFontWeight = uikit.EffectiveMonoFontFamily(a.cfg.MonoFontFamily), a.cfg.EffectiveMonoFontWeight()
	c.SetTheme(a.themeFor(p))
	c.SetMenuPresentation(ui.PopoverMenus)
	a.applyWindowButtonsTheme(pick(p.Dark, mygo.ThemeDark, mygo.ThemeLight))
	for _, t := range a.pendingToasts {
		c.AddToast(ui.Toast{ID: t.ID, Title: t.Title, Description: t.Description, Type: t.Kind, Timeout: pick(t.Timeout > 0, t.Timeout, 3400*time.Millisecond), Action: t.Action, OnAction: t.OnAction})
	}
	a.pendingToasts = nil
	c.Root().Lang(a.EffectiveLocale()).Direction(pick(a.IsRTL(), ui.RightToLeft, ui.LeftToRight)).Background(p.Canvas).TextColor(p.Text).FontWeight(p.FW(400))
	if c.Shortcut(0, ui.KeyEscape) && !a.overlays.HandleEscape() && !a.closeDevNetworkOnEscape() && !a.isTerminalFocused(c) && a.query != "" {
		a.query = ""
	}
	if !a.overlays.HasBlockingModal() {
		a.handleGlobalShortcuts(c)
	}
	mainCol := func(sideW float32) {
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			a.renderTopBar(c, p, sideW)
			if a.loadErr != "" {
				renderStripBanner(c, p, "err-banner", p.WarningSoft, p.Warning.Alpha(0.35), p.Warning, uikit.IconAlert, i18n.Tf("t_nav_banner_readonly", i18n.Args{"err": a.loadErr}))
			}
			if a.scanning {
				renderStripBanner(c, p, "scan-banner", p.AccentSoft, p.AccentBorder, p.Text, nil, firstNonEmpty(a.scanStage, i18n.T("t_nav_scan_default_stage")))
			}
			a.renderMainContentWithDevNetwork(c, p)
		})
	}
	ui.Column(c).Fill().Children(func() {
		body := ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Draw(func(pt *ui.Painter, r ui.Rect) { uikit.PaintCanvasAtmosphere(pt, r, p) })
		railW := pick(!a.IsCJK() || a.cfg.EffectiveFontSize() >= 15, float32(224), float32(railWidth))
		prog := body.Animate("rail", uikit.BoolToFloat(!a.cfg.SidebarCollapsed), 180*time.Millisecond)
		body.Children(func() {
			if a.isWorkspaceMode() {
				if cw, ok := host.LookupService[host.CodeWorkspacePort](a.services); ok && !a.cfg.SidebarCollapsed {
					sw := cw.SidebarWidth()
					onClick(ui.Split(c.Key("cws-sidebar-split"), &sw, func() { uikit.StyleNavSidebar(ui.Column(c).Fill(), p).Children(func() { cw.RenderSidebar(c, p) }) }, func() { mainCol(sw + 1) }).SplitLimits(ui.SplitLimits{FirstMin: 210, FirstMax: 440, SecondMin: 560}).SplitReset(260).Grow(1).MinHeight(0).Changed(), func() { cw.SetSidebarWidth(sw) })
					return
				}
			} else if w := railW * prog; w > 0.5 {
				ui.Row(c).Width(w).Shrink(0).AlignItems(ui.Stretch).Clip().BorderWidth(0, 1, 0, 0).BorderColor(p.NavDivider).Children(func() {
					uikit.StyleNavSidebar(ui.Column(c).Width(railW).Shrink(0).MarginStart(w-railW), p).Children(func() { a.renderSidebar(c, p) })
				})
				mainCol(w + 1)
				return
			}
			mainCol(0)
		})
		a.renderStatusBar(c, p)
	})
	func() { defer applog.Recover("shell.ui", "render_overlays", nil); a.overlays.RenderAll(c, p) }()
}

func renderStripBanner(c *ui.Context, p uikit.Palette, key string, bg, bd, fg ui.Color, icon *ui.SVG, text string) {
	ui.Row(c.Key(key)).Selectable().FillWidth().Padding(5, 14).Gap(8).Background(bg).BorderWidth(0, 0, 1, 0).BorderColor(bd).AlignItems(ui.Center).Children(func() {
		pick(icon != nil, func() { ui.Icon(c, icon).Size(14, 14).TextColor(fg).Shrink(0) }, func() { ui.Box(c).Size(6, 6).Radius(99).Background(p.Accent).Shrink(0) })()
		ui.Text(c, text).FontSize(p.FS(11.5)).TextColor(fg).Grow(1).SingleLine()
	})
}

func (a *App) renderSidebar(c *ui.Context, p uikit.Palette) {
	bar := c.TitleBar()
	rtlInset := a.IsRTL() && bar.Right > 0
	ui.Row(c).Unselectable().Height(effectiveTopBarHeight(bar)).Shrink(0).PaddingLeft(pick(rtlInset, float32(10), float32(12))).PaddingRight(pick(rtlInset, bar.Right+8, float32(12))).Gap(9).AlignItems(ui.Center).Clip().DragWindow().BorderWidth(0, 0, 1, 0).BorderColor(p.NavDivider).Children(func() {
		ui.Image(c, uikit.IconBrand).Size(26, 26).Shrink(0)
		if !rtlInset {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, "AGENTDECK").FontSize(p.FS(12.5)).FontWeight(p.FW(700)).LetterSpacing(1.1).TextColor(p.NavText).SingleLine()
				if a.opts.Demo || a.opts.DevMode {
					ui.Text(c, i18n.T(pick(a.opts.Demo, "t_nav_demo_badge", pick(a.opts.UseRealData, "t_nav_dev_real_badge", "t_nav_dev_badge")))).FontSize(p.FS(9)).FontWeight(p.FW(700)).TextColor(pick(a.opts.Demo, p.NavTextMuted, pick(a.opts.UseRealData, p.Warning, p.Cyan))).SingleLine()
				}
			})
		}
	})
	ui.Scroll(c).Unselectable().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(8, 8).Gap(9).Children(func() {
			for _, g := range []struct {
				id  host.ModuleGroup
				key string
			}{{host.GroupAgents, "t_nav_group_agents"}, {host.GroupTools, "t_nav_group_tools"}, {host.GroupConnect, "t_nav_group_connect"}} {
				if feats := a.registry.VisibleByGroup(g.id); len(feats) > 0 {
					ui.Column(c).Gap(2).Children(func() {
						ui.Text(c, i18n.T(g.key)).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).LetterSpacing(0.6).TextColor(p.NavTextMuted).Padding(2, 8, 4, 8)
						for _, f := range feats {
							m, badge := f.Meta(), ""
							if m.Badge != nil {
								badge = m.Badge()
							}
							onClick(renderNavItem(c, p, "mod-"+string(m.ID), m.DisplayLabel(), m.Icon, a.activeModule == m.ID, m.Loading != nil && m.Loading(), m.AccentDot != nil && m.AccentDot(), badge), func() { a.SetActiveModule(m.ID) })
						}
					})
				}
			}
		})
	})
	ui.Column(c).Padding(6, 8).Gap(2).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.NavDivider).Children(func() {
		onClick(renderNavItem(c, p, "side-settings", i18n.T("t_nav_action_settings"), uikit.IconSettings, !a.isWorkspaceMode() && a.activeModule == host.ModuleSettings, false, false, ""), func() { a.Navigate(host.ModuleSettings, "general") })
	})
}

func renderNavItem(c *ui.Context, p uikit.Palette, key, label string, icon *ui.SVG, active, loading, dot bool, badge string) bool {
	btn := ui.ButtonBase(c.Key(key)).FillWidth().Height(30).Padding(0, 8).Radius(p.ControlRadius).Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(label)
	if active {
		btn.Background(p.NavActiveBg).Border(1, p.NavActiveBorder)
	} else if btn.Hovered() {
		btn.Background(p.NavHoverBg)
	}
	btn.Children(func() {
		ui.Box(c).Size(2.5, 14).Radius(2).Background(pick(active, p.NavActiveAccent, ui.Transparent)).Shrink(0)
		ui.Icon(c, pick(icon != nil, icon, uikit.IconLayers)).Size(14, 14).TextColor(pick(active, p.NavActiveAccent, p.NavTextMuted)).Shrink(0)
		ui.Text(c, label).FontSize(p.FS(12.5)).FontWeight(p.FW(pick(active, 600, 500))).TextColor(pick(active, p.NavActiveText, p.NavTextSecondary)).Grow(1).SingleLine()
		if loading {
			uikit.RenderLoadingDots(c, "ld-"+key, p.Accent, 3)
		} else if dot {
			ui.Box(c).Size(6, 6).Radius(99).Background(p.Success).Shrink(0)
		}
		if !loading && badge != "" {
			uikit.RenderBadge(c, p, pick(active, p.AccentSoft, p.NavBadgeBg), pick(active, p.Accent, p.NavBadgeFg), badge)
		}
	})
	return btn.Clicked()
}

func (a *App) renderTopBar(c *ui.Context, p uikit.Palette, sideW float32) {
	bar, ws := c.TitleBar(), a.isWorkspaceMode()
	rightPad := max(float32(12), pick(a.IsRTL() && sideW > 0.5, bar.Right+10-sideW, bar.Right+10))
	leftPad := pick(a.IsRTL() || sideW <= 0.5, max(float32(10), bar.Left+10), float32(10))
	uikit.StyleTopBar(ui.Row(c).Unselectable().Height(effectiveTopBarHeight(bar)).Shrink(0).PaddingLeft(leftPad).PaddingRight(rightPad).Gap(7).AlignItems(ui.Center).Clip().DragWindow().BorderWidth(0, 0, 1, 0).BorderColor(p.Divider), p).Children(func() {
		onClick(uikit.RenderIconButton(c, p, "toggle-rail", uikit.IconSidebar, i18n.T(pick(a.cfg.SidebarCollapsed, "t_nav_topbar_expand_sidebar", "t_nav_topbar_collapse_sidebar")), false), a.ToggleSidebar)
		onClick(uikit.RenderPillButton(c, p, "topbar-mode", pick(ws, uikit.IconSliders, uikit.IconCode), i18n.T(pick(ws, "t_codews_mode_console", "t_codews_mode_workbench")), ws), func() { a.SetSidebarMode(pick(ws, "console", "workspace")) })
		focused := a.searchInput.Focused(c)
		uikit.StyleInputBox(ui.Row(c).Grow(1).Shrink(1).MinWidth(120).MaxWidth(440).Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).Clip(), p, focused).Children(func() {
			ui.Icon(c, uikit.IconSearch).Size(13.5, 13.5).TextColor(pick(focused, p.Accent, p.TextMuted)).Shrink(0)
			ui.TextInputBase(c.Key("global-search"), &a.query).Bind(&a.searchInput).Grow(1).MinWidth(0).FontSize(p.FS(12.5)).TextColor(p.Text).Placeholder(searchPlaceholderForModule(a.activeModule, ws)).Label(i18n.T("t_nav_topbar_global_search"))
			onClick(a.query != "" && uikit.RenderIconButton(c, p, "clear-search", uikit.IconClose, i18n.T("t_nav_topbar_clear_search"), false), func() { a.query = "" })
		})
		ui.Spacer(c)
		a.renderTopBarDevNetworkPill(c, p)
		a.renderTopBarAwakeAndNotifyPills(c, p)
		onClick(uikit.RenderIconButton(c, p, "topbar-lang", uikit.IconGlobe, i18n.InfoFor(a.EffectiveLocale()).NativeName, a.hubUI.LangPopoverOpen), func() { a.togglePopover(&a.hubUI.LangPopoverOpen) })
		mode := a.effectiveAppearanceMode()
		onClick(uikit.RenderIconButton(c, p, "cycle-theme", pick(mode == appcfg.AppearanceLight, uikit.IconSun, pick(mode == appcfg.AppearanceDark, uikit.IconMoon, uikit.IconThemeAuto)), i18n.T(pick(mode == appcfg.AppearanceLight, "t_nav_topbar_appearance_light", pick(mode == appcfg.AppearanceDark, "t_nav_topbar_appearance_dark", "t_nav_topbar_appearance_system"))), false), func() {
			a.CycleAppearance()
			a.TrackFeature(string(telemetry.CategorySwitch), "topbar.appearance.cycle", string(a.activeModule), nil)
		})
		onClick(uikit.RenderPillButton(c, p, "topbar-settings", uikit.IconSettings, i18n.T("t_nav_action_settings"), a.activeModule == host.ModuleSettings && !ws), func() { a.Navigate(host.ModuleSettings, "general") })
	})
}

func (a *App) renderActiveModule(c *ui.Context, p uikit.Palette) {
	if a.renderCrashMsg != "" {
		uikit.RenderModuleCrashBoundary(c, p, a.renderCrashMsg, a.renderCrashFile, func() { a.renderCrashMsg, a.renderCrashFile = "", "" }, func() { a.Navigate(host.ModuleSettings, "logs") })
		return
	}
	var target host.Feature
	if a.isWorkspaceMode() { target, _ = a.registry.Get(host.ModuleCodeWorkspace) }
	if target == nil {
		if f, ok := a.registry.Get(a.activeModule); ok { target = f } else if all := a.registry.All(); len(all) > 0 { target = all[0] }
	}
	if target == nil {
		ui.Column(c).Fill().Center().Padding(24).Children(func() { ui.Text(c, "AgentDeck").FontSize(p.FS(16)).FontWeight(p.FW(700)).TextColor(p.TextSecondary) })
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			rep := applog.ReportRecoveredPanic("shell.ui", "render_module_"+string(target.ID()), rec, map[string]any{"module": string(target.ID())})
			a.renderCrashMsg, a.renderCrashFile = rep.Summary, rep.FileName
		}
	}()
	target.Render(c, p)
}

func (a *App) renderStatusBar(c *ui.Context, p uikit.Palette) {
	ui.Row(c).Selectable().Height(max(float32(statusBarH), p.FS(statusBarH))).Shrink(0).Padding(0, 12).Gap(12).AlignItems(ui.Center).Background(p.StatusBar).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Children(func() {
		if a.opts.DevMode && !a.opts.Demo {
			uikit.RenderBadge(c, p, pick(a.opts.UseRealData, p.WarningSoft, p.CyanSoft), pick(a.opts.UseRealData, p.Warning, p.Cyan), pick(a.opts.UseRealData, "DEV · REAL", "DEV"))
		}
		ui.Text(c, i18n.Tf("t_nav_status_envs", i18n.Args{"count": len(a.Environments())})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		if gw, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok {
			on := gw.Running()
			lbl, col := pick(on, i18n.Tf("t_nav_topbar_gateway_on", i18n.Args{"addr": firstNonEmpty(gw.Addr(), a.cfg.EffectiveGatewayAddr())}), i18n.T("t_nav_topbar_gateway_off")), pick(on, p.Success, p.TextMuted)
			onClick(renderBarPill(c, p, true, "sb-gw", lbl, lbl, col, ui.Transparent, ui.Transparent, col, nil, ""), func() { a.SetActiveModule(host.ModuleGateway) })
		}
		if netPort, ok := host.LookupService[host.NetworkProbePort](a.services); ok {
			tot, pend, fail := netPort.Summary()
			lbl, col := pick(pend > 0, i18n.Tf("t_network_statusbar_checking", i18n.Args{"done": tot - pend, "total": tot}), pick(fail > 0, i18n.Tf("t_network_statusbar_fail", i18n.Args{"count": fail}), pick(tot > 0, i18n.Tf("t_network_statusbar_ok", i18n.Args{"ok": tot, "total": tot}), i18n.T("t_network_statusbar_not_checked")))), pick(pend > 0, p.Accent, pick(fail > 0, p.Warning, pick(tot > 0, p.Success, p.TextMuted)))
			onClick(renderBarPill(c, p, true, "sb-net", lbl, i18n.T("t_network_statusbar_switch_a11y"), col, ui.Transparent, ui.Transparent, col, nil, ""), func() { a.SetActiveModule(host.ModuleNetwork) })
		}
		ui.Spacer(c)
		if !a.scanning && !a.lastScanAt.IsZero() {
			ts := uikit.FormatDateTimeWithTZ(a.lastScanAt, a.cfg.EffectiveLocation(), a.cfg.NormalizedTimeZone())
			ui.Text(c, pick(a.lastScanElap > 0, i18n.Tf("t_nav_status_last_scan_elapsed", i18n.Args{"time": ts, "sec": fmt.Sprintf("%.2f", a.lastScanElap.Seconds())}), i18n.Tf("t_nav_status_last_scan", i18n.Args{"time": ts}))).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		}
		refLbl := i18n.T(pick(a.scanning, "t_nav_action_scanning", "t_nav_action_refresh"))
		onClick(renderBarPill(c, p, true, "sb-refresh", refLbl, refLbl, ui.Transparent, ui.Transparent, ui.Transparent, pick(a.scanning, p.Accent, p.TextSecondary), uikit.IconRefresh, "") && !a.scanning, a.RefreshAll)
	})
}

func renderBarPill(c *ui.Context, p uikit.Palette, compact bool, key, label, tip string, dot, bg, bd, fg ui.Color, icon *ui.SVG, badge string) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(pick(compact, float32(18), float32(28))).Padding(0, pick(compact, float32(6), float32(9))).Radius(99).AlignItems(ui.Center).Gap(pick(compact, float32(4), float32(5))).Cursor(ui.CursorPointer).Label(tip).Shrink(0)
	if compact {
		onClick(btn.Hovered(), func() { btn.Background(p.AccentSoft) })
	} else {
		btn.Background(pick(bg.A > 0, bg, pick(btn.Hovered(), p.SurfaceSub, p.Card))).Border(1, pick(bg.A > 0, bd, pick(btn.Hovered(), p.BorderStrong, p.Border)))
	}
	btn.Children(func() {
		onClick(dot.A > 0, func() {
			ui.Box(c).Size(pick(compact, float32(5.5), float32(6)), pick(compact, float32(5.5), float32(6))).Radius(99).Background(dot).Shrink(0)
		})
		onClick(icon != nil, func() {
			ui.Icon(c, icon).Size(pick(compact, float32(11), float32(12.5)), pick(compact, float32(11), float32(12.5))).TextColor(fg).Shrink(0)
		})
		ui.Text(c, label).FontSize(p.FS(pick(compact, float32(10.5), float32(11.5)))).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(fg).SingleLine()
		onClick(badge != "", func() {
			ui.Box(c).MinWidth(16).Height(16).Padding(0, 4).Radius(99).Background(p.Danger).Center().Shrink(0).Children(func() {
				ui.Text(c, badge).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
		})
	})
	return btn.Clicked()
}

func (a *App) isTerminalFocused(c *ui.Context) bool {
	if tc, ok := host.LookupService[host.TerminalControlPort](a.services); ok && tc.HasFocusedTerminal(c) {
		return true
	}
	cw, ok := host.LookupService[host.CodeWorkspacePort](a.services)
	return a.isWorkspaceMode() && ok && cw.IsTerminalOnlyLayout()
}

func (a *App) handleGlobalShortcuts(c *ui.Context) {
	a.handleDevNetworkShortcut(c)
	onClick(c.Shortcut(ui.Cmd|ui.Shift, ui.KeyD), a.CycleAppearance)
	onClick(c.Shortcut(ui.Cmd, ui.KeyComma), func() {
		inSet := a.activeModule == host.ModuleSettings && !a.isWorkspaceMode()
		a.Navigate(pick(inSet, a.fallbackConsoleModule(), host.ModuleSettings), pick(inSet, any(nil), any("general")))
	})
	onClick(c.Shortcut(ui.Cmd|ui.Shift, ui.KeySlash), func() {
		if cg, ok := host.LookupService[host.CommandGuidePort](a.services); ok {
			cg.ToggleDrawer()
		}
	})
	if a.registry.DispatchShortcut(c) || a.isTerminalFocused(c) {
		return
	}
	step := func(d int) {
		if next := min(appcfg.MaxUIScale, max(appcfg.MinUIScale, a.cfg.EffectiveUIScale()+d)); next != a.cfg.EffectiveUIScale() {
			a.cfg.UIScale = next
			a.syncWindowMinimumSize()
			a.saveAppConfigDebounced(180 * time.Millisecond)
			a.pushToast(i18n.T(pick(d == 0, "t_settings_scale_reset_title", "t_settings_scale_adjusted_title")), i18n.Tf("t_settings_scale_current_desc", i18n.Args{"scale": next}), "info")
		}
	}
	onClick(c.Shortcut(ui.Cmd, ui.KeyK), a.OpenCommandPalette)
	onClick(c.Shortcut(ui.Cmd, ui.KeyF) || (!c.FocusTakesText() && c.Shortcut(0, ui.KeySlash)), func() { a.searchInput.SelectAll() })
	onClick(c.Shortcut(ui.Cmd, ui.KeySlash) || (!c.FocusTakesText() && c.Shortcut(ui.Shift, ui.KeySlash)), a.OpenShortcutsModal)
	onClick(c.Shortcut(ui.Cmd, ui.KeyR), a.RefreshAll)
	onClick(c.Shortcut(ui.Cmd, ui.KeyEqual), func() { step(5) })
	onClick(c.Shortcut(ui.Cmd, ui.KeyMinus), func() { step(-5) })
	onClick(c.Shortcut(ui.Cmd, ui.Key0), func() { step(appcfg.DefaultUIScale - a.cfg.EffectiveUIScale()) })
	for _, f := range a.registry.All() {
		if m := f.Meta(); m.ShortcutKey != 0 && c.Shortcut(ui.Cmd, m.ShortcutKey) {
			a.SetActiveModule(m.ID)
			break
		}
	}
}

func effectiveTopBarHeight(bar ui.TitleBar) float32 {
	return max(float32(topBarHeight), max(bar.Height, bar.Bottom))
}
func (a *App) isWorkspaceMode() bool { return a.cfg.NormalizedSidebarMode() == "workspace" }
func (a *App) effectiveAppearanceMode() appcfg.AppearanceMode {
	return pick(a.opts.AppearanceOverride != "", a.opts.AppearanceOverride, a.cfg.Appearance())
}
func (a *App) drawerTransition() ui.ElementTransition {
	return pick(a.IsRTL(), uikit.DrawerMotionRTL, uikit.DrawerMotion)
}
func searchPlaceholderForModule(m host.ModuleID, ws bool) string {
	return pick(ws, i18n.T("t_codews_topbar_search_placeholder"), i18n.Lookup("t_nav_search_"+strings.ToLower(string(m)), i18n.T("t_nav_search_agents")))
}
func (a *App) EffectiveDark(systemDark bool) bool {
	m := a.effectiveAppearanceMode()
	return pick(m == appcfg.AppearanceLight, false, pick(m == appcfg.AppearanceDark, true, systemDark))
}
func (a *App) themeFor(p uikit.Palette) *ui.Theme {
	preset, bright, loc := a.cfg.NormalizedThemePreset(), a.cfg.EffectiveThemeBrightness(), a.EffectiveLocale()
	font, fs := uikit.EffectiveUIFontFamilyForLocale(a.cfg.NormalizedFontStyle(), a.cfg.CustomFontFamily, loc), a.cfg.EffectiveFontSize()
	if a.theme.theme == nil || a.theme.dark != p.Dark || a.theme.preset != preset || a.theme.bright != bright || a.theme.font != font || a.theme.fontSize != fs || a.theme.loc != loc {
		a.theme = themeCache{theme: uikit.BuildUIThemeWithOptions(p, font, float32(fs)), dark: p.Dark, preset: preset, bright: bright, font: font, fontSize: fs, loc: loc}
	}
	return a.theme.theme
}
func (a *App) modalWidth(c *ui.Context, cjkW, nonCJKDelta float32) float32 {
	w := cjkW + pick(!a.IsCJK(), nonCJKDelta, float32(0))
	if winW, _ := c.Size(); winW > 0 && winW-32 < w {
		return max(float32(300), winW-32)
	}
	return w
}
