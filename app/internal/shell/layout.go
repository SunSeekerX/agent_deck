package shell

import (
	"fmt"
	"math"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (topBarHeight, railWidth, statusBarH = 46, 204, 26)
func onClick(ok bool, fn func()) { if ok { fn() } }
func (a *App) currentPalette(c *ui.Context) uikit.Palette {
	sysDark := c != nil && ui.Untrack(func() bool { th := c.Theme(); return th != nil && th.Dark })
	p := uikit.PaletteForOptions(a.cfg.NormalizedThemePreset(), a.EffectiveDark(sysDark), a.cfg.EffectiveThemeBrightness())
	p.FontScale, p.FontWeight = a.cfg.EffectiveFontScale(), a.cfg.EffectiveFontWeight()
	p.MonoFont, p.MonoFontWeight = uikit.EffectiveMonoFontFamily(a.cfg.MonoFontFamily), a.cfg.EffectiveMonoFontWeight()
	return p
}
func (a *App) paletteKey() string { return fmt.Sprintf("%s|%s|%d|%d|%.2f|%d|%s|%d|%s", a.cfg.NormalizedThemePreset(), a.effectiveAppearanceMode(), a.cfg.EffectiveThemeBrightness(), a.cfg.EffectiveFontSize(), a.cfg.EffectiveFontScale(), a.cfg.EffectiveFontWeight(), a.cfg.NormalizedFontStyle(), a.cfg.EffectiveMonoFontWeight(), a.EffectiveLocale()) }

func (a *App) syncWindowTheme(c *ui.Context, bump bool) {
	zoom, palKey, rtl := a.cfg.EffectiveUIScaleFactor(), a.paletteKey(), a.IsRTL()
	key := fmt.Sprintf("%.3f|%s|%v", zoom, palKey, rtl)
	if key == a.lastSyncKey { return }
	a.lastSyncKey = key
	c.SetZoom(zoom)
	p := a.currentPalette(c)
	c.SetTheme(a.themeFor(p))
	c.SetMenuPresentation(ui.PopoverMenus)
	a.applyWindowButtonsTheme(pick(p.Dark, mygo.ThemeDark, mygo.ThemeLight))
	c.Root().Lang(a.EffectiveLocale()).Direction(pick(rtl, ui.RightToLeft, ui.LeftToRight))
	if bump && a.themeRev != nil { a.themeRev.Set(a.themeRev.Peek() + 1) }
}
func (a *App) flushPendingToasts(c *ui.Context) {
	if a.clearActiveToasts {
		a.clearActiveToasts = false
		c.CloseToast("")
	}
	if len(a.pendingToasts) == 0 { return }
	for _, t := range a.pendingToasts {
		c.AddToast(ui.Toast{ID: t.ID, Title: t.Title, Description: t.Description, Type: t.Kind, Timeout: pick(t.Timeout > 0, t.Timeout, 3400*time.Millisecond), Action: t.Action, OnAction: t.OnAction})
	}
	a.pendingToasts = nil
}

func (a *App) inConversation() bool { return !a.isWorkspaceMode() && a.activeModule == host.ModuleAssistant }
func (a *App) showConsole() {
	if a.activeModule != host.ModuleAssistant { a.SetSidebarMode("console"); return }
	id := a.lastConsole
	if _, ok := a.registry.Get(id); !ok { id = a.fallbackConsoleModule() }
	a.Navigate(id, nil)
}
func (a *App) View() {
	c := ui.Current()
	a.setVisible(!c.WindowHidden().Peek())
	ui.Watch(func() bool { return c.WindowActive().Get() && !c.WindowHidden().Get() }, func(active, wasActive bool) {
		if wasActive && !active { uistore.Publish(a.events, host.PrivacyRelockEvent{}) }
	})
	ui.Watch(c.WindowHidden().Get, func(hidden, _ bool) { a.setVisible(!hidden) })
	a.syncWindowTheme(c, false)
	if len(a.pendingToasts) > 0 { c.After(0, func() { a.flushPendingToasts(c) }) }
	ui.Watch(uikit.UIRev().Get, func(_, _ uint64) { a.syncWindowTheme(c, true); a.flushPendingToasts(c); if !a.inBgTick.Load() { a.WakeScheduler() } })
	c.Root().Style(
		s.Background(func() s.Color { _ = a.themeRev.Get(); return a.currentPalette(c).Canvas }),
		s.TextColor(func() s.Color { _ = a.themeRev.Get(); return a.currentPalette(c).Text }),
		s.FontWeight(func() s.Weight { _ = a.themeRev.Get(); return s.Weight(a.currentPalette(c).FW(400)) }),
	)
	a.registerGlobalShortcuts()

	mainCol := func(sideW float32) {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			a.renderTopBar(sideW)
			ui.DynamicOn(func() string {
				_ = uikit.UIRev().Get()
				if a.loadErr == "" && !a.scanning { return "" }
				return fmt.Sprintf("%s|%v|%s|%s", a.loadErr, a.scanning, a.scanStage, a.paletteKey())
			}, func(k string) {
				if k == "" { return }
				p := a.currentPalette(ui.Current())
				if a.loadErr != "" { uikit.RenderStripBanner(p, "err-banner", p.WarningSoft, p.Warning.Alpha(0.35), p.Warning, uikit.IconAlert, i18n.Tf("t_nav_banner_readonly", i18n.Args{"err": a.loadErr})) }
				if a.scanning { uikit.RenderStripBanner(p, "scan-banner", p.AccentSoft, p.AccentBorder, p.Text, nil, firstNonEmpty(a.scanStage, i18n.T("t_nav_scan_default_stage"))) }
			})
			a.renderMainContentWithDevNetwork()
		})
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		body := ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Draw(func(pt *ui.Painter, r ui.Rect) { uikit.PaintCanvasAtmosphere(pt, r, a.currentPalette(c)) })
		body.Children(func() {
			ui.DynamicOn(func() string {
				_ = uikit.UIRev().Get()
				_, hasCW := host.LookupService[host.CodeWorkspacePort](a.services)
				return fmt.Sprintf("%v|%v|%v|%v|%s", a.isWorkspaceMode(), hasCW, a.cfg.SidebarCollapsed, a.inConversation(), a.paletteKey())
			}, func(_ string) {
				p := a.currentPalette(ui.Current())
				if a.inConversation() { mainCol(0); return }
				railW := a.sidebarRailWidth()
				if a.isWorkspaceMode() {
					if cw, ok := host.LookupService[host.CodeWorkspacePort](a.services); ok && !a.cfg.SidebarCollapsed {
						sw := cw.SidebarWidth()
						sp := ui.Split(uikit.BindFloat32(&sw, func(v float32) { cw.SetSidebarWidth(v) }), func() {
							uikit.StyleNavSidebar(ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)), p).Children(func() { a.renderSidebarModeHeader(p); cw.RenderSidebar(p) })
						}, func() { mainCol(sw + 1) }).Limits(ui.SplitLimits{FirstMin: 210, FirstMax: 440, SecondMin: 560}).Reset(260)
						sp.Key("cws-sidebar-split").Style(s.Grow(1), s.MinHeight(0))
						return
					}
				} else if !a.cfg.SidebarCollapsed {
					ui.Row().Style(s.Width(railW), s.NoShrink(true), s.Align(s.Stretch), s.Overflow(s.Clip), s.BorderColor(p.NavDivider), s.BorderWidth(0, 1, 0, 0)).Children(func() {
						uikit.StyleNavSidebar(ui.Column().Style(s.Width(railW), s.NoShrink(true)), p).Children(func() { a.renderSidebarModeHeader(p); a.renderSidebar() })
					})
					mainCol(railW + 1)
					return
				}
				mainCol(0)
			})
		})
		ui.Show(func() bool { _ = uikit.UIRev().Get(); return !a.inConversation() }, a.renderStatusBar)
	})
	a.renderUnifiedOverlays()
}
func (a *App) renderUnifiedOverlays() {
	ui.DynamicOn(func() int { _ = uikit.UIRev().Get(); return a.overlays.Len() }, func(_ int) {
		a.overlays.Each(func(spec host.OverlaySpec) {
			if spec.Render == nil { return }
			sp := spec
			run := func() { defer applog.Recover("shell.ui", "render_overlay_"+sp.ID, nil); sp.Render(a.currentPalette(ui.Current())) }
			if sp.Kind == uistore.OverlayPassive {
				run()
			} else if sp.IsOpen != nil {
				ui.Show(func() bool { _ = uikit.OverlayWakeRev().Get(); return sp.IsOpen() }, func() {
					ui.DynamicOn(func() string { _ = uikit.UIRev().Get(); return a.paletteKey() }, func(_ string) { run() })
				})
			} else {
				ui.DynamicOn(func() string { uikit.TrackChrome(); return a.paletteKey() }, func(_ string) { run() })
			}
		})
	})
}
func (a *App) renderBrandLogoButton(p uikit.Palette, key string) {
	tip := "AgentDeck " + updater.DisplayVersion()
	btn := ui.ButtonBase().Key(key).Style(uikit.SizeAttr(26, 26), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.Background(p.NavHoverBg)), uikit.ControlMotion).Label(tip).Tooltip(tip)
	btn.Children(func() { ui.Image(uikit.IconBrand).Style(uikit.SizeAttr(20, 20), s.NoShrink(true)) })
	btn.OnClick(uikit.Action(func() { a.Navigate(host.ModuleSettings, "about") }))
}
func (a *App) renderModeSwitcher(p uikit.Palette, key string) bool {
	_, hasCW := host.LookupService[host.CodeWorkspacePort](a.services); _, hasAs := a.registry.Get(host.ModuleAssistant)
	if !hasCW && !hasAs { return false }
	labels, acts := []string{i18n.T("t_codews_mode_console")}, []func(){a.showConsole}
	if hasCW { labels, acts = append(labels, i18n.T("t_codews_mode_workbench")), append(acts, func() { a.SetSidebarMode("workspace") }) }
	if hasAs { labels, acts = append(labels, i18n.T("t_assistant_chat")), append(acts, func() { a.Navigate(host.ModuleAssistant, "chat") }) }
	current := func() int { return pick(a.inConversation() && hasAs, len(labels)-1, pick(a.isWorkspaceMode() && hasCW, 1, 0)) }
	uikit.RenderViewSwitcher(p, current, func(index int) { if index >= 0 && index < len(acts) { acts[index]() } }, i18n.T("t_codews_mode_switch"), labels...).Key(key)
	return true
}
func (a *App) renderSidebarModeHeader(p uikit.Palette) {
	bar := ui.Current().TitleBar().Peek()
	ui.Row().Unselectable().Style(s.Height(effectiveTopBarHeight(bar)), s.NoShrink(true), s.Padding(0, pick(a.IsRTL() && bar.Right > 0, bar.Right+8, float32(8)), 0, 8), s.Gap(6), s.Align(s.Center), s.Overflow(s.Clip), s.BorderColor(p.NavDivider), s.BorderWidth(0, 0, 1, 0)).DragWindow().Children(func() {
		ui.DynamicOn(func() string {
			_ = uikit.UIRev().Get()
			_, hasCW := host.LookupService[host.CodeWorkspacePort](a.services); _, hasAs := a.registry.Get(host.ModuleAssistant)
			return fmt.Sprintf("%v|%v|%v|%v|%s", a.isWorkspaceMode(), a.inConversation(), hasCW, hasAs, a.paletteKey())
		}, func(_ string) {
			curP := a.currentPalette(ui.Current())
			a.renderBrandLogoButton(curP, "side-brand-logo")
			if !a.renderModeSwitcher(curP, "sidebar-mode") { a.renderVersionTagButton(curP, "side-version-btn", curP.NavActiveBg, curP.NavActiveAccent) }
		})
	})
}
func (a *App) sidebarStructSig() string { _ = uikit.UIRev().Get(); return fmt.Sprintf("%s|%d", a.paletteKey(), a.registry.Version()) }
func (a *App) renderSidebar() {
	ui.DynamicOn(a.sidebarStructSig, func(_ string) {
		p := a.currentPalette(ui.Current())
		navSV := ui.ScrollView().Key("console-nav-scroll").Unselectable().Style(s.Grow(1), s.MinHeight(0))
		uikit.AttachResponsiveWheelScroll(navSV, nil)
		navSV.Children(func() {
			ui.Column().Style(s.Padding(6, 6), s.Gap(10)).Children(func() {
				for _, g := range []struct{ id host.ModuleGroup; key string }{{host.GroupAgents, "t_nav_group_agents"}, {host.GroupTools, "t_nav_group_tools"}, {host.GroupConnect, "t_nav_group_connect"}} {
					if feats := a.registry.VisibleByGroup(g.id); len(feats) > 0 {
						ui.Column().Style(s.Gap(2)).Children(func() {
							ui.Text(i18n.T(g.key)).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.LetterSpacing(0.6), s.TextColor(p.NavTextMuted), s.Padding(2, 8, 4, 8))
							for _, f := range feats {
								feat, m := f, f.Meta()
								modID := m.ID
								renderReactiveNavItem(p, "mod-"+string(modID), m.DisplayLabel(), m.Icon, func() bool { uikit.TrackChrome(); return !a.isWorkspaceMode() && a.activeModule == modID }, feat, func() { a.SetActiveModule(modID) })
							}
						})
					}
				}
			})
		})
		ui.Column().Style(s.Padding(6, 6, 8, 6), s.Gap(2), s.NoShrink(true)).Children(func() {
			renderReactiveNavItem(p, "side-settings", i18n.T("t_nav_action_settings"), uikit.IconSettings, func() bool { uikit.TrackChrome(); return (!a.isWorkspaceMode() && a.activeModule == host.ModuleSettings) || a.overlays.TopOpenID() == "settings_drawer" }, nil, a.toggleSettings)
		})
	})
}
func (a *App) sidebarRailWidth() float32 {
	fs := a.cfg.EffectiveFontSize()
	if !a.IsCJK() { return pick(fs >= 17, float32(244), pick(fs >= 15, float32(232), float32(224))) }
	return pick(fs >= 17, float32(232), pick(fs >= 15, float32(224), float32(railWidth)))
}
func renderReactiveNavItem(p uikit.Palette, key, label string, icon *ui.SVG, isActive func() bool, feat host.Feature, onTap func()) ui.Element {
	hovered := ui.NewSignal(false)
	stateCol := func(act, hov, idle s.Color) func() s.Color { return func() s.Color { if isActive != nil && isActive() { return act }; if hovered.Get() { return hov }; return idle } }
	btn := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.Height(max(float32(30), p.FS(26))), s.Padding(0, 6), s.Radius(p.ControlRadius), s.Justify(s.Start), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer), s.Background(stateCol(p.NavActiveBg, p.NavHoverBg, s.Transparent)), uikit.ControlMotion).Label(label).Tooltip(label)
	btn.OnHover(hovered.Set)
	btn.Children(func() {
		ui.Box().Style(uikit.SizeAttr(3, 14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Show(func() bool { return isActive != nil && isActive() }, func() { ui.Box().Style(uikit.SizeAttr(2.5, 14), s.Radius(2), s.Background(p.NavActiveAccent), uikit.NavIndicatorMotion) }) })
		ui.Icon(pick(icon != nil, icon, uikit.IconLayers)).Style(uikit.SizeAttr(14, 14), s.NoShrink(true), s.TextColor(stateCol(p.NavActiveAccent, p.NavText, p.NavTextMuted)))
		ui.Text(label).Style(s.FontSize(p.FS(12.5)), s.Grow(1), s.SingleLine(true), s.FontWeight(func() s.Weight { return s.Weight(p.FW(pick(isActive != nil && isActive(), 600, 500))) }), s.TextColor(stateCol(p.NavActiveText, p.NavText, p.NavTextSecondary)))
		if feat != nil {
			type navMeta struct{ active, loading, dot bool; badge string }
			ui.DynamicOn(func() navMeta {
				uikit.TrackChrome()
				cur := feat.Meta()
				ld, dt, bg := cur.Loading != nil && cur.Loading(), cur.AccentDot != nil && cur.AccentDot(), ""
				if !ld && cur.Badge != nil { bg = cur.Badge() }
				return navMeta{isActive != nil && isActive(), ld, dt, bg}
			}, func(ms navMeta) {
				if ms.loading { uikit.RenderLoadingDots("ld-"+key, p.Accent, 3) } else if ms.dot { ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(p.Success), s.NoShrink(true)) }
				if !ms.loading && ms.badge != "" { uikit.RenderBadge(p, pick(ms.active, p.AccentSoft, p.NavBadgeBg), pick(ms.active, p.Accent, p.NavBadgeFg), ms.badge) }
			})
		}
	})
	if onTap != nil { btn.OnClick(uikit.Action(onTap)) }
	return btn
}
func (a *App) renderTopBar(sideW float32) {
	c := ui.Current()
	p0, bar := a.currentPalette(c), c.TitleBar().Peek()
	rightPad := max(float32(12), pick(a.IsRTL() && sideW > 0.5, bar.Right+10-sideW, bar.Right+10))
	leftPad := pick(a.IsRTL() || sideW <= 0.5, max(float32(8), bar.Left+8), float32(10))
	if a.querySig == nil { a.querySig = ui.NewSignal(a.query) } else if a.querySig.Peek() != a.query { a.querySig.Set(a.query) }

	top := uikit.StyleTopBar(ui.Row().Unselectable().Style(s.Height(effectiveTopBarHeight(bar)), s.NoShrink(true), s.Padding(0, rightPad, 0, leftPad), s.Gap(6), s.Align(s.Center), s.Overflow(s.Clip), s.BorderColor(p0.Divider), s.BorderWidth(0, 0, 1, 0)).DragWindow(), p0)
	top.Children(func() {
		ui.DynamicOn(func() string {
			_ = uikit.UIRev().Get()
			_, hasCW := host.LookupService[host.CodeWorkspacePort](a.services); _, hasAs := a.registry.Get(host.ModuleAssistant)
			return fmt.Sprintf("%v|%v|%v|%v|%v|%s", a.cfg.SidebarCollapsed, a.isWorkspaceMode(), a.inConversation(), hasCW, hasAs, a.paletteKey())
		}, func(_ string) {
			p := a.currentPalette(ui.Current())
			if !a.inConversation() {
				if a.cfg.SidebarCollapsed { a.renderBrandLogoButton(p, "topbar-brand-logo"); a.renderModeSwitcher(p, "topbar-mode"); a.renderVersionTagButton(p, "topbar-version-btn", p.AccentSoft, p.Accent) }
				uikit.RenderIconButton(p, "toggle-rail", uikit.IconSidebar, i18n.T(pick(a.cfg.SidebarCollapsed, "t_nav_topbar_expand_sidebar", "t_nav_topbar_collapse_sidebar")), false, a.ToggleSidebar)
			} else { icon, _, tip := appearanceMeta(a.effectiveAppearanceMode()); a.renderBrandLogoButton(p, "chat-brand-logo"); a.renderModeSwitcher(p, "topbar-mode"); a.renderVersionTagButton(p, "chat-version-btn", p.AccentSoft, p.Accent); uikit.RenderIconButton(p, "cycle-theme", icon, tip, false, func() { a.CycleAppearance(); a.TrackFeature(string(telemetry.CategorySwitch), "topbar.appearance.cycle", string(a.activeModule), nil) }) }
		})
		if a.inConversation() { a.searchInput = nil } else {
			qActive := func() bool { return strings.TrimSpace(a.querySig.Get()) != "" }
			searchRow := uikit.StyleInputBox(ui.Row().Style(s.Grow(4), s.Shrink(1), s.MinWidth(64), s.MaxWidth(440), s.Height(30), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.Overflow(s.Clip)).Tooltip(i18n.T("t_nav_topbar_global_search")), p0, false)
			searchRow.Style(s.Background(func() s.Color { return pick(qActive(), p0.AccentSoft, p0.SurfaceSub) }), s.BorderColor(func() s.Color { return pick(qActive(), p0.AccentBorder, p0.Border) }))
			searchRow.Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(func() s.Color { return pick(qActive(), p0.Accent, p0.TextMuted) }), s.NoShrink(true))
				inp := ui.TextInputBase(a.querySig).Placeholder(func() string { uikit.TrackChrome(); return searchPlaceholderForModule(a.activeModule, a.isWorkspaceMode()) }).OnChange(func() { a.query = a.querySig.Peek(); uikit.BumpQuery() })
				inp.Key("global-search").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p0.FS(12.5)), s.TextColor(p0.Text)).Label(i18n.T("t_nav_topbar_global_search"))
				a.searchInput = inp
				ui.Show(func() bool { return a.querySig.Get() != "" }, func() { uikit.RenderIconButton(a.currentPalette(ui.Current()), "clear-search", uikit.IconClose, i18n.T("t_nav_topbar_clear_search"), false, func() { a.SetQuery("") }) })
			})
		}
		ui.Spacer()
		actions := uikit.TopBarActions{
			Awake: func() { a.togglePopover(&a.hubUI.AwakePopoverOpen) }, Notify: a.ToggleNotificationCenter,
			Privacy: func() { host.TogglePrivacyMask(a) }, PrivacyActive: func() bool { return a.cfg.PrivacyMask },
			Language: func() { a.togglePopover(&a.hubUI.LangPopoverOpen) }, LanguageName: i18n.InfoFor(a.EffectiveLocale()).NativeName,
			Appearance: func() { a.CycleAppearance(); a.TrackFeature(string(telemetry.CategorySwitch), "topbar.appearance.cycle", string(a.activeModule), nil) },
			Settings: a.toggleSettings,
		}
		tight := uikit.RenderBarOverflow(top, p0, leftPad+rightPad, func() { a.renderTopBarUpdatePill(); a.renderTopBarDevNetworkPill() }, actions)
		ui.DynamicOn(func() string {
			_ = uikit.UIRev().Get()
			return fmt.Sprintf("%d|%v|%s|%v|%v|%s|%v|%v|%d|%s", tight.Get(), a.cfg.PrivacyMask, a.activeModule, a.isWorkspaceMode(), a.inConversation(), a.effectiveAppearanceMode(), a.hubUI.LangPopoverOpen, a.hubUI.NotifyOpen, a.hubUI.UnreadCount, a.paletteKey())
		}, func(_ string) {
			p, ws := a.currentPalette(ui.Current()), a.isWorkspaceMode()
			if tight.Peek() == 2 { return }
			if a.inConversation() {
				if tight.Peek() == 0 { a.renderNotifyPill(p, false, "topbar-notify") }
				uikit.RenderPrivacyToggleButton(p, "topbar-privacy", a.cfg.PrivacyMask, true, actions.Privacy)
				uikit.RenderIconButton(p, "topbar-lang", uikit.IconGlobe, actions.LanguageName, a.hubUI.LangPopoverOpen, actions.Language)
				uikit.RenderPillButton(p, "topbar-settings", uikit.IconSettings, i18n.T("t_nav_action_settings"), a.activeModule == host.ModuleSettings && !ws, actions.Settings)
			}
		})
	})
}
func (a *App) renderActiveModuleSlot() {
	ui.DynamicOn(func() string {
		_ = uikit.UIRev().Get()
		return fmt.Sprintf("%v|%s|%s|%s|%d", a.isWorkspaceMode(), a.activeModule, a.renderCrashMsg, a.paletteKey(), a.registry.Len())
	}, func(_ string) {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), uikit.PageEnterMotion).Children(func() { a.renderActiveModule(a.currentPalette(ui.Current())) })
	})
}
func (a *App) renderActiveModule(p uikit.Palette) {
	if a.renderCrashMsg != "" {
		uikit.RenderModuleCrashBoundary(p, a.renderCrashMsg, a.renderCrashFile, uikit.Action(func() { a.renderCrashMsg, a.renderCrashFile = "", "" }), uikit.Action(func() { a.Navigate(host.ModuleSettings, "logs") }))
		return
	}
	var target host.Feature
	if a.isWorkspaceMode() { target, _ = a.registry.Get(host.ModuleCodeWorkspace) }
	if target == nil {
		if f, ok := a.registry.Get(a.activeModule); ok { target = f } else if all := a.registry.All(); len(all) > 0 { target = all[0] }
	}
	if target == nil {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() { ui.Text("AgentDeck").Style(s.FontSize(p.FS(16)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary)) })
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			rep := applog.ReportRecoveredPanic("shell.ui", "render_module_"+string(target.ID()), rec, map[string]any{"module": string(target.ID())})
			a.renderCrashMsg, a.renderCrashFile = rep.Summary, rep.FileName
		}
	}()
	target.Render(p)
}
func (a *App) statusBarSig() string {
	uikit.TrackChrome()
	gwRun, gwAddr, netTot, netPend, netFail := false, "", 0, 0, 0
	if gw, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok { gwRun, gwAddr = gw.Running(), gw.Addr() }
	if np, ok := host.LookupService[host.NetworkProbePort](a.services); ok { netTot, netPend, netFail = np.Summary() }
	remSec := int(max(time.Until(a.hubUI.AwakeTimerUntil), 0) / time.Second)
	return fmt.Sprintf("%s|%v|%d|%v|%s|%d:%d:%d|%v|%d|%d|%s|%v|%v|%d|%v|%v|%d|%v", a.paletteKey(), a.cfg.PrivacyMask, a.EnvironmentCount(), gwRun, gwAddr, netTot, netPend, netFail, a.scanning, a.lastScanAt.UnixNano(), a.lastScanElap.Milliseconds(), a.cfg.NormalizedAwakeMode(), a.hubUI.AwakeActive, a.hubUI.AwakePopoverOpen, remSec, a.hubUI.LangPopoverOpen, a.hubUI.NotifyOpen, a.hubUI.UnreadCount, (!a.isWorkspaceMode() && a.activeModule == host.ModuleSettings) || a.overlays.TopOpenID() == "settings_drawer")
}
func (a *App) renderStatusBar() {
	ui.DynamicOn(a.statusBarSig, func(_ string) {
		p := a.currentPalette(ui.Current())
		ui.Row().Selectable().Style(s.Height(max(float32(statusBarH), p.FS(statusBarH))), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.Align(s.Center), s.Background(p.StatusBar), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			if a.opts.DevMode && !a.opts.Demo { uikit.RenderBadge(p, pick(a.opts.UseRealData, p.WarningSoft, p.CyanSoft), pick(a.opts.UseRealData, p.Warning, p.Cyan), pick(a.opts.UseRealData, "DEV · REAL", "DEV")) }
			ui.Text(i18n.Tf("t_nav_status_envs", i18n.Args{"count": a.EnvironmentCount()})).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			if gw, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok {
				lbl, col := i18n.T("t_nav_topbar_gateway_off"), p.TextMuted
				if gw.Running() {
					addr := firstNonEmpty(gw.Addr(), a.cfg.EffectiveGatewayAddr())
					if a.cfg.PrivacyMask { addr = privacy.MaskEndpoint(addr) }
					lbl, col = i18n.Tf("t_nav_topbar_gateway_on", i18n.Args{"addr": addr}), p.Success
				}
				uikit.RenderBarPill(p, true, "sb-gw", lbl, lbl, col, s.Transparent, s.Transparent, col, nil, "", func() { a.SetActiveModule(host.ModuleGateway) })
			}
			if netPort, ok := host.LookupService[host.NetworkProbePort](a.services); ok {
				tot, pend, fail := netPort.Summary()
				lbl, col := i18n.T("t_network_statusbar_not_checked"), p.TextMuted
				if pend > 0 { lbl, col = i18n.Tf("t_network_statusbar_checking", i18n.Args{"done": tot - pend, "total": tot}), p.Accent } else if fail > 0 { lbl, col = i18n.Tf("t_network_statusbar_fail", i18n.Args{"count": fail}), p.Warning } else if tot > 0 { lbl, col = i18n.Tf("t_network_statusbar_ok", i18n.Args{"ok": tot, "total": tot}), p.Success }
				uikit.RenderBarPill(p, true, "sb-net", lbl, i18n.T("t_network_statusbar_switch_a11y"), col, s.Transparent, s.Transparent, col, nil, "", func() { a.SetActiveModule(host.ModuleNetwork) })
			}
			ui.Spacer()
			if !a.scanning && !a.lastScanAt.IsZero() {
				ts := uikit.FormatDateTimeWithTZ(a.lastScanAt, a.cfg.EffectiveLocation(), a.cfg.NormalizedTimeZone())
				scanTxt := i18n.Tf("t_nav_status_last_scan", i18n.Args{"time": ts})
				if a.lastScanElap > 0 { scanTxt = i18n.Tf("t_nav_status_last_scan_elapsed", i18n.Args{"time": ts, "sec": fmt.Sprintf("%.2f", a.lastScanElap.Seconds())}) }
				ui.Text(scanTxt).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			}
			a.renderStatusBarAwakePill(p)
			uikit.RenderBarPill(p, true, "sb-privacy", i18n.T(pick(a.cfg.PrivacyMask, "t_privacy_pill_on", "t_privacy_pill_off")), i18n.T(pick(a.cfg.PrivacyMask, "t_privacy_tip_on", "t_privacy_tip_off")), s.Transparent, pick(a.cfg.PrivacyMask, p.AccentSoft, p.WarningSoft), pick(a.cfg.PrivacyMask, p.AccentBorder, p.Warning), pick(a.cfg.PrivacyMask, p.Accent, p.Warning), pick(a.cfg.PrivacyMask, uikit.IconEyeOff, uikit.IconEye), "", func() { host.TogglePrivacyMask(a) })
			uikit.RenderBarPill(p, true, "sb-lang", i18n.InfoFor(a.EffectiveLocale()).NativeName, i18n.T("t_settings_lang_title"), s.Transparent, pick(a.hubUI.LangPopoverOpen, p.AccentSoft, s.Transparent), pick(a.hubUI.LangPopoverOpen, p.AccentBorder, s.Transparent), pick(a.hubUI.LangPopoverOpen, p.Accent, p.TextSecondary), uikit.IconGlobe, "", func() { a.togglePopover(&a.hubUI.LangPopoverOpen) })
			themeIcon, themeLbl, themeTip := appearanceMeta(a.effectiveAppearanceMode())
			uikit.RenderBarPill(p, true, "sb-theme", themeLbl, themeTip, s.Transparent, s.Transparent, s.Transparent, p.TextSecondary, themeIcon, "", func() { a.CycleAppearance(); a.TrackFeature(string(telemetry.CategorySwitch), "statusbar.appearance.cycle", string(a.activeModule), nil) })
			a.renderNotifyPill(p, true, "sb-notify")
			setAct, setLbl := (!a.isWorkspaceMode() && a.activeModule == host.ModuleSettings) || ui.Untrack(func() bool { return a.overlays.TopOpenID() == "settings_drawer" }), i18n.T("t_nav_action_settings")
			uikit.RenderBarPill(p, true, "sb-settings", setLbl, setLbl, s.Transparent, pick(setAct, p.AccentSoft, s.Transparent), pick(setAct, p.AccentBorder, s.Transparent), pick(setAct, p.Accent, p.TextSecondary), uikit.IconSettings, "", a.toggleSettings)
			a.renderVersionTagButton(p, "sb-version-btn", p.AccentSoft, p.Accent)
			refLbl := i18n.T(pick(a.scanning, "t_nav_action_scanning", "t_nav_action_refresh"))
			uikit.RenderBarPill(p, true, "sb-refresh", refLbl, refLbl, s.Transparent, s.Transparent, s.Transparent, pick(a.scanning, p.Accent, p.TextSecondary), uikit.IconRefresh, "", func() { if !a.scanning { a.RefreshAll() } })
		})
	})
}
func (a *App) renderVersionTagButton(p uikit.Palette, key string, bg, fg s.Color) {
	btn := ui.ButtonBase().Key(key).Style(s.Padding(1, 5), s.Radius(4), s.Background(bg), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.Background(p.AccentSoft)), uikit.ControlMotion).Label(i18n.T("t_settings_updater_check_now"))
	btn.Children(func() { ui.Text(updater.DisplayVersion()).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true)) })
	btn.OnClick(uikit.Action(func() { if upd, ok := host.LookupService[host.AppUpdaterPort](a.services); ok { upd.OpenUpdateModal() } else { a.Navigate(host.ModuleSettings, "about") } }))
}
func (a *App) renderTopBarUpdatePill() {
	ui.DynamicOn(func() string {
		uikit.TrackChrome()
		var rev uint64
		if upd, ok := host.LookupService[host.AppUpdaterPort](a.services); ok { rev = upd.Revision() }
		return fmt.Sprintf("%d|%s", rev, a.paletteKey())
	}, func(_ string) {
		upd, ok := host.LookupService[host.AppUpdaterPort](a.services)
		if !ok { return }
		snap, p := upd.Snapshot(), a.currentPalette(ui.Current())
		var lbl string
		var dot, bg, bd, fg s.Color
		var icon *ui.SVG
		switch snap.Phase {
		case host.AppUpdateReady: lbl, dot, bg, bd, fg, icon = i18n.Tf("t_settings_updater_topbar_ready", i18n.Args{"version": snap.LatestVersion}), p.Success, p.AccentSoft, p.Accent, p.Accent, uikit.IconRefresh
		case host.AppUpdateDownloading: lbl, dot, bg, bd, fg, icon = i18n.Tf("t_settings_updater_topbar_downloading", i18n.Args{"version": snap.LatestVersion, "pct": snap.Percent}), p.Accent, p.AccentSoft, p.AccentBorder, p.Accent, uikit.IconDownload
		case host.AppUpdateAvailable: lbl, dot, bg, bd, fg, icon = i18n.Tf("t_settings_updater_topbar_available", i18n.Args{"version": snap.LatestVersion}), p.Cyan, p.CyanSoft, p.AccentBorder, p.Accent, uikit.IconDownload
		case host.AppUpdateApplying: lbl, dot, bg, bd, fg, icon = i18n.T("t_settings_updater_topbar_applying"), p.Warning, p.WarningSoft, p.Warning, p.Warning, uikit.IconRefresh
		default: return
		}
		uikit.RenderBarPill(p, false, "topbar-update-pill", lbl, lbl, dot, bg, bd, fg, icon, "", upd.OpenUpdateModal)
	})
}
func (a *App) isTerminalFocused() bool {
	if tc, ok := host.LookupService[host.TerminalControlPort](a.services); ok && tc.HasFocusedTerminal() { return true }
	cw, ok := host.LookupService[host.CodeWorkspacePort](a.services)
	if a.isWorkspaceMode() && ok { if ft, ok := cw.(interface{ HasFocusedTerminal() bool }); ok && ft.HasFocusedTerminal() { return true }; return cw.IsTerminalOnlyLayout() }
	return false
}
func (a *App) focusGlobalSearch() { if a.searchInput != nil { a.searchInput.Focus(); a.searchInput.SetTextSelection(0, math.MaxInt) } }
func (a *App) registerGlobalShortcuts() {
	a.registerDevNetworkShortcuts()
	ui.Shortcut(0, ui.KeyEscape, uikit.Action(func() { if !a.overlays.HandleEscape() && !a.closeDevNetworkOnEscape() && !a.isTerminalFocused() && a.query != "" { a.SetQuery("") } }))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyD, uikit.Action(func() { if !a.overlays.HasBlockingModal() { a.CycleAppearance() } }))
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyP, uikit.Action(func() { if !a.isTerminalFocused() { host.TogglePrivacyMask(a) } }))
	ui.Shortcut(ui.Cmd, ui.KeyComma, uikit.Action(func() { if !a.overlays.HasBlockingModal() { a.toggleSettings() } }))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeySlash, uikit.Action(func() { if !a.overlays.HasBlockingModal() { if cg, ok := host.LookupService[host.CommandGuidePort](a.services); ok { cg.ToggleDrawer() } } }))
	step := func(d int, reset bool) {
		if a.overlays.HasBlockingModal() || a.isTerminalFocused() { return }
		if next := min(appcfg.MaxUIScale, max(appcfg.MinUIScale, a.cfg.EffectiveUIScale()+d)); next != a.cfg.EffectiveUIScale() {
			a.cfg.UIScale = next; a.syncWindowMinimumSize(); a.saveAppConfigDebounced(180 * time.Millisecond)
			a.Toast(host.ToastSpec{ID: "ui-scale", Title: i18n.T(pick(reset, "t_settings_scale_reset_title", "t_settings_scale_adjusted_title")), Description: i18n.Tf("t_settings_scale_current_desc", i18n.Args{"scale": next}), Kind: "info"})
		}
	}
	guard := func(fn func()) func() { return uikit.Action(func() { if !a.overlays.HasBlockingModal() && !a.isTerminalFocused() { fn() } }) }
	ui.Shortcut(ui.Cmd, ui.KeyK, guard(a.OpenCommandPalette))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyP, guard(a.OpenCommandPalette))
	ui.Shortcut(0, ui.KeyF1, guard(a.OpenCommandPalette))
	ui.Shortcut(ui.Cmd, ui.KeyB, guard(func() { if !a.inConversation() { a.ToggleSidebar() } }))
	ui.Shortcut(ui.Cmd, ui.KeyF, guard(a.focusGlobalSearch))
	ui.Shortcut(0, ui.KeySlash, func() { if !ui.Current().FocusTakesText() && !a.overlays.HasBlockingModal() && !a.isTerminalFocused() { a.focusGlobalSearch() } })
	ui.Shortcut(ui.Cmd, ui.KeySlash, guard(a.OpenShortcutsModal))
	ui.Shortcut(ui.Shift, ui.KeySlash, func() { if !ui.Current().FocusTakesText() && !a.overlays.HasBlockingModal() && !a.isTerminalFocused() { a.OpenShortcutsModal() } })
	ui.Shortcut(ui.Cmd, ui.KeyR, guard(a.RefreshAll))
	ui.Shortcut(ui.Cmd, ui.KeyEqual, uikit.Action(func() { step(5, false) }))
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, uikit.Action(func() { step(5, false) }))
	ui.Shortcut(ui.Cmd, ui.KeyMinus, uikit.Action(func() { step(-5, false) }))
	ui.Shortcut(ui.Cmd, ui.Key0, uikit.Action(func() { step(appcfg.DefaultUIScale-a.cfg.EffectiveUIScale(), true) }))
	for _, f := range a.registry.All() {
		if m := f.Meta(); m.ShortcutKey != 0 { modID := m.ID; ui.Shortcut(ui.Cmd, m.ShortcutKey, guard(func() { a.SetActiveModule(modID) })) }
		if sp, ok := f.(host.ShortcutProvider); ok { sp.HandleShortcut() }
	}
}
func effectiveTopBarHeight(bar ui.TitleBar) float32 { return max(float32(topBarHeight), max(bar.Height, bar.Bottom)) }
func (a *App) isWorkspaceMode() bool               { return a.cfg.NormalizedSidebarMode() == "workspace" }
func (a *App) effectiveAppearanceMode() appcfg.AppearanceMode { return pick(a.opts.AppearanceOverride != "", a.opts.AppearanceOverride, a.cfg.Appearance()) }
func appearanceMeta(m appcfg.AppearanceMode) (*ui.SVG, string, string) { return pick(m == appcfg.AppearanceLight, uikit.IconSun, pick(m == appcfg.AppearanceDark, uikit.IconMoon, uikit.IconThemeAuto)), i18n.T(pick(m == appcfg.AppearanceLight, "t_settings_appearance_light", pick(m == appcfg.AppearanceDark, "t_settings_appearance_dark", "t_settings_appearance_system"))), i18n.T(pick(m == appcfg.AppearanceLight, "t_nav_topbar_appearance_light", pick(m == appcfg.AppearanceDark, "t_nav_topbar_appearance_dark", "t_nav_topbar_appearance_system"))) }
func (a *App) drawerTransition() s.Attr            { return pick(a.IsRTL(), uikit.DrawerMotionRTL, uikit.DrawerMotion) }
func searchPlaceholderForModule(m host.ModuleID, ws bool) string { return pick(ws, i18n.T("t_codews_topbar_search_placeholder"), i18n.Lookup("t_nav_search_"+strings.ToLower(string(m)), i18n.T("t_nav_search_agents"))) }
func (a *App) EffectiveDark(systemDark bool) bool { m := a.effectiveAppearanceMode(); return pick(m == appcfg.AppearanceLight, false, pick(m == appcfg.AppearanceDark, true, systemDark)) }
func (a *App) themeFor(p uikit.Palette) *ui.Theme {
	preset, bright, loc := a.cfg.NormalizedThemePreset(), a.cfg.EffectiveThemeBrightness(), a.EffectiveLocale()
	font, fs := uikit.EffectiveUIFontFamilyForLocale(a.cfg.NormalizedFontStyle(), a.cfg.CustomFontFamily, loc), a.cfg.EffectiveFontSize()
	if a.theme.theme == nil || a.theme.dark != p.Dark || a.theme.preset != preset || a.theme.bright != bright || a.theme.font != font || a.theme.fontSize != fs || a.theme.loc != loc {
		a.theme = themeCache{theme: uikit.BuildUIThemeWithOptions(p, font, p.FS(12)), dark: p.Dark, preset: preset, bright: bright, font: font, fontSize: fs, loc: loc}
	}
	return a.theme.theme
}
func (a *App) modalWidth(cjkW, nonCJKDelta float32) float32 {
	w := cjkW + pick(!a.IsCJK(), nonCJKDelta, float32(0))
	if sz := ui.Current().Size().Peek(); sz.Width > 0 && sz.Width-32 < w { return max(float32(300), sz.Width-32) }
	return w
}
