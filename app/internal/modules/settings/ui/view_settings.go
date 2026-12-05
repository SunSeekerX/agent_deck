package ui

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
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	syncbundle "agent_deck/internal/modules/settings/sync_bundle"
	"github.com/egoist/mygo/ui"
)

const settingsTopBarHeight float32 = 46

var startupWindowPresets = []struct {
	LabelKey string
	W, H     int
}{
	{"t_settings_window_preset_compact", 1120, 720},
	{"t_settings_window_preset_standard", 1280, 800},
	{"t_settings_window_preset_wide", 1440, 900},
	{"t_settings_window_preset_large", 1600, 980},
	{"t_settings_window_preset_fhd", 1920, 1040},
}

type settingsSectionMeta struct {
	ID       string
	LabelKey string
	DescKey  string
	Icon     *ui.SVG
}

var settingsSections = []settingsSectionMeta{
	{"general", "t_settings_sec_general", "t_settings_sec_general_desc", uikit.IconSettings},
	{"appearance", "t_settings_sec_appearance", "t_settings_sec_appearance_desc", uikit.IconPalette},
	{"terminal", "t_settings_sec_terminal", "t_settings_sec_terminal_desc", uikit.IconTerminal},
	{"gateway", "t_settings_sec_gateway", "t_settings_sec_gateway_desc", uikit.IconGateway},
	{"storage", "t_settings_sec_storage", "t_settings_sec_storage_desc", uikit.IconDisk},
	{"logs", "t_settings_sec_logs", "t_settings_sec_logs_desc", uikit.IconFile},
	{"heatmap", "t_settings_sec_heatmap", "t_settings_sec_heatmap_desc", uikit.IconMonitor},
	{"about", "t_settings_sec_about", "t_settings_sec_about_desc", uikit.IconInfo},
}

func findSettingsSectionMeta(id string) settingsSectionMeta {
	for _, s := range settingsSections {
		if s.ID == id {
			return s
		}
	}
	return settingsSections[0]
}

func (m *Controller) drawerTransition() ui.ElementTransition {
	if m.host != nil && m.host.IsRTL() {
		return uikit.DrawerMotionRTL
	}
	return uikit.DrawerMotion
}

// renderSettingsPage 渲染默认主内容区偏好设置（左侧分区导航 + 右侧宽屏分栏卡片 / 内嵌热力图 / 关于页）
func (m *Controller) renderSettingsPage(c *ui.Context, p uikit.Palette) {
	if m.winWidthInput == "" || m.winHeightInput == "" {
		m.syncWindowSizeInputs()
	}
	if m.settingsSection == "" {
		m.settingsSection = "general"
	}
	activeMeta := findSettingsSectionMeta(m.settingsSection)
	q := ""
	if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
		q = strings.ToLower(strings.TrimSpace(m.host.Query()))
	}

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// 顶部标题与模式切换栏
		ui.Row(c).Padding(10, 16).Gap(10).AlignItems(ui.Center).Wrap().Background(p.TopBar).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			ui.Box(c).Size(28, 28).Radius(p.ControlRadius).Background(p.AccentSoft).Center().Shrink(0).Children(func() {
				ui.Icon(c, activeMeta.Icon).Size(15, 15).TextColor(p.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_settings_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					ui.Text(c, "·").FontSize(p.FS(13)).TextColor(p.TextMuted).SingleLine()
					ui.Text(c, i18n.T(activeMeta.LabelKey)).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
				})
				ui.Text(c, i18n.T(activeMeta.DescKey)).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
				if uikit.RenderPillButton(c, p, "set-page-to-drawer", uikit.IconSidebar, i18n.T("t_settings_btn_switch_drawer"), false) {
					m.setSettingsLayout(appcfg.SettingsLayoutDrawer)
				}
				if m.settingsSection != "heatmap" && m.settingsSection != "about" {
					if uikit.RenderPrimaryAction(c, p, "set-page-save", uikit.IconCheck, i18n.T("t_settings_save_button")) {
						m.commitWindowSizeInputs(false)
						m.pushToast(i18n.T("t_settings_saved_toast"), "", "success")
					}
				}
				if uikit.RenderPillButton(c, p, "set-page-back", uikit.IconClose, i18n.T("t_settings_btn_back"), false) {
					m.closeSettings()
				}
			})
		})

		// 主体双栏：左侧功能分区导航 + 右侧宽屏配置区
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(202).Shrink(0).FillHeight().Background(p.Rail).
				BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
				ui.Scroll(c).Unselectable().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).Padding(10, 8).Gap(3).Children(func() {
						for _, sec := range settingsSections {
							secCopy := sec
							active := q == "" && m.settingsSection == secCopy.ID
							label := i18n.T(secCopy.LabelKey)
							btn := ui.ButtonBase(c.Key("set-nav-"+secCopy.ID)).FillWidth().Height(33).Padding(0, 9).Radius(p.ControlRadius).
								Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(label)
							if active {
								btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
							} else if btn.Hovered() {
								btn.Background(p.SurfaceSub)
							}
							btn.Children(func() {
								barCol := ui.Transparent
								if active {
									barCol = p.Accent
								}
								ui.Box(c).Size(2.5, 14).Radius(2).Background(barCol).Shrink(0)
								fg := p.TextSecondary
								ic := p.TextMuted
								wt := 500
								if active {
									fg = p.Accent
									ic = p.Accent
									wt = 600
								}
								ui.Icon(c, secCopy.Icon).Size(14, 14).TextColor(ic).Shrink(0)
								ui.Text(c, label).FontSize(p.FS(12.5)).FontWeight(p.FW(wt)).TextColor(fg).Grow(1).SingleLine()
								if secCopy.ID == "heatmap" && m.telemetry != nil {
									if n := m.telemetry.Snapshot().TotalEvents; n > 0 {
										uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", n))
									}
								} else if secCopy.ID == "logs" {
									if len(m.logs.Crashes) > 0 {
										uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, fmt.Sprintf("%d", len(m.logs.Crashes)))
									}
								} else if secCopy.ID == "about" {
									bg, tFg := p.SurfaceSub, p.TextMuted
									if m.updateResult != nil && m.updateResult.HasUpdate {
										bg, tFg = p.SuccessSoft, p.Success
									}
									uikit.RenderTinyTag(c, p, bg, tFg, updater.DisplayVersion())
								}
							})
							if btn.Clicked() {
								m.settingsSection = secCopy.ID
								if secCopy.ID == "about" {
									m.refreshAboutSnapshot()
								} else if secCopy.ID == "storage" {
									m.refreshStorageStatsAsync()
									m.ensureBackupListLoaded()
								} else if secCopy.ID == "logs" {
									m.refreshLogsAndCrashesAsync()
								}
								if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
									m.host.SetQuery("")
								}
							}
						}
					})
				})
			})

			if q == "" && m.settingsSection == "heatmap" {
				ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
					m.renderHeatmapModule(c, p)
				})
				return
			}

			ui.Scroll(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				secRad := max(p.CardRadius-1, 6)
				secBg := p.Card
				ui.Column(c).Selectable().FillWidth().Padding(16, 22, 24, 22).AlignItems(ui.Start).Children(func() {
					ui.Column(c).FillWidth().MaxWidth(880).Gap(14).Children(func() {
						if q != "" {
							matched := m.renderSettingsSearchResults(c, p, secRad, secBg, q, false)
							if !matched {
								ui.Column(c).FillWidth().Padding(32, 16).Center().Gap(8).Children(func() {
									ui.Icon(c, uikit.IconSearch).Size(24, 24).TextColor(p.TextMuted)
									ui.Text(c, i18n.T("t_settings_search_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
								})
							}
							return
						}
						if m.settingsSection != "logs" {
							m.syncLogsWatchState(false)
						}
						m.renderSettingsSectionByID(c, p, secRad, secBg, m.settingsSection, false)
					})
				})
			})
		})
	})
}

// renderSettingsDrawer 渲染右侧滑出偏好设置抽屉浮层
func (m *Controller) renderSettingsDrawer(c *ui.Context, p uikit.Palette) {
	if !m.settingsOpen {
		return
	}
	topOffset := settingsTopBarHeight + 8
	winW, _ := c.Size()
	panelW := float32(520)
	if winW > 0 && winW-24 < panelW {
		panelW = max(320, winW-24)
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("settings-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(22).Children(func() {
			if m.winWidthInput == "" || m.winHeightInput == "" {
				m.syncWindowSizeInputs()
			}
			if m.settingsDrawerFilter == "" {
				m.settingsDrawerFilter = "all"
			}
			back := ui.Box(c.Key("settings-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.settingsOpen = false
			}

			panel := ui.Column(c.Key("settings-panel")).Absolute().Top(topOffset).End(10).Bottom(10).Width(panelW).
				Clip().ZIndex(2).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_settings_title")).
				Transition(m.drawerTransition())
			uikit.StyleFloatingPanel(panel, p, 14, true)

			panel.Children(func() {
				ui.Row(c).Height(settingsTopBarHeight).Shrink(0).Padding(0, 14).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_settings_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if uikit.RenderPillButton(c, p, "set-drawer-to-page", uikit.IconFocus, i18n.T("t_settings_btn_open_page"), false) {
						m.setSettingsLayout(appcfg.SettingsLayoutPage)
					}
					if uikit.RenderIconButton(c, p, "close-settings", uikit.IconClose, i18n.T("t_common_close_esc"), false) {
						m.settingsOpen = false
					}
				})
				ui.Box(c).Height(1).FillWidth().Background(p.Divider)

				ui.Row(c).Padding(8, 14).Gap(5).Wrap().AlignItems(ui.Center).Background(p.TopBar).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
					if uikit.RenderToggleChip(c, p, "setd-sec-all", i18n.T("t_settings_sec_all"), m.settingsDrawerFilter == "all") {
						m.settingsDrawerFilter = "all"
					}
					for _, sec := range settingsSections {
						if uikit.RenderToggleChip(c, p, "setd-sec-"+sec.ID, i18n.T(sec.LabelKey), m.settingsDrawerFilter == sec.ID) {
							m.settingsDrawerFilter = sec.ID
							if sec.ID == "about" {
								m.refreshAboutSnapshot()
							} else if sec.ID == "logs" {
								m.refreshLogsAndCrashesAsync()
							}
						}
					}
				})

				if m.settingsDrawerFilter == "heatmap" {
					ui.Column(c).Grow(1).MinHeight(0).Children(func() {
						m.renderHeatmapModule(c, p)
					})
					return
				}

				ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
					secRad := max(p.CardRadius-2, 5)
					secBg := p.Card
					if p.UseLiquidGlass {
						secBg = p.Card.Alpha(0.74)
					} else if p.DrawerBlurRadius > 0 {
						secBg = p.Card.Alpha(0.84)
					}
					ui.Column(c).Selectable().Padding(14, 16).Gap(14).Children(func() {
						if m.settingsDrawerFilter == "all" {
							m.renderSettingsSectionGeneral(c, p, secRad, secBg, true)
							m.renderSettingsSectionAppearance(c, p, secRad, secBg)
							m.renderSettingsSectionTerminal(c, p, secRad, secBg)
							m.renderSettingsSectionGateway(c, p, secRad, secBg)
							m.renderSettingsSectionStorage(c, p, secRad, secBg, true)
						} else {
							m.renderSettingsSectionByID(c, p, secRad, secBg, m.settingsDrawerFilter, true)
						}
					})
				})
			})
		})
	})
}

func (m *Controller) renderSettingsSectionByID(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color, id string, inDrawer bool) {
	switch id {
	case "appearance":
		m.renderSettingsSectionAppearance(c, p, secRad, secBg)
	case "terminal":
		m.renderSettingsSectionTerminal(c, p, secRad, secBg)
	case "gateway":
		m.renderSettingsSectionGateway(c, p, secRad, secBg)
	case "storage":
		m.renderSettingsSectionStorage(c, p, secRad, secBg, inDrawer)
	case "logs":
		m.renderSettingsSectionLogs(c, p, secRad, secBg)
	case "about":
		m.renderSettingsSectionAbout(c, p, secRad, secBg, inDrawer)
	default:
		m.renderSettingsSectionGeneral(c, p, secRad, secBg, inDrawer)
	}
}

func (m *Controller) renderSettingsSearchResults(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color, q string, inDrawer bool) bool {
	sectionKeywords := []struct {
		id     string
		keys   []string
		tokens []string
	}{
		{"general", []string{
			"t_settings_sec_general", "t_settings_sec_general_desc",
			"t_settings_layout_title", "t_settings_lang_title", "t_settings_tz_title",
			"t_settings_window_title", "t_settings_role_heatmap_title",
		}, []string{"window", "locale", "language", "timezone"}},
		{"appearance", []string{
			"t_settings_sec_appearance", "t_settings_sec_appearance_desc",
			"t_settings_appearance_title", "t_settings_brightness_title", "t_settings_theme_title",
			"t_settings_fileicons_title", "t_settings_scale_title", "t_settings_fontsize_title",
			"t_settings_uifont_title", "t_settings_monofont_title",
		}, []string{"theme", "dark", "light", "font", "scale"}},
		{"terminal", []string{
			"t_settings_sec_terminal", "t_settings_sec_terminal_desc",
			"t_settings_scan_title", "t_settings_scan_include_wsl", "t_settings_terminal_title",
		}, []string{"terminal", "wsl", "pwsh", "wt"}},
		{"gateway", []string{
			"t_settings_sec_gateway", "t_settings_sec_gateway_desc",
			"t_settings_gateway_title", "t_settings_snapshots_max_title", "t_settings_desktop_title",
		}, []string{"gateway", "mcp", "tray", "shortcut", "awake"}},
		{"storage", []string{
			"t_settings_sec_storage", "t_settings_sec_storage_desc",
			"t_settings_storage_title", "t_settings_backup_list_title",
			"t_sync_bundle_card_title", "t_sync_webdav_card_title",
			"t_feeds_card_title", "t_settings_updater_title",
		}, []string{"webdav", "bundle", "aes", "gcm", "sync", "feed", "backup", "update"}},
		{"logs", []string{
			"t_settings_sec_logs", "t_settings_sec_logs_desc",
			"t_logs_policy_card_title", "t_logs_crashes_card_title",
			"t_logs_live_card_title", "t_logs_btn_export_bundle",
		}, []string{"log", "logs", "crash", "panic", "debug", "error", "jsonl", "diagnostic", "stack"}},
		{"about", []string{
			"t_settings_sec_about", "t_settings_sec_about_desc",
			"t_about_build_card_title", "t_about_stack_card_title",
			"t_about_runtime_card_title", "t_about_deps_card_title",
		}, []string{"mygo", "duckdb", "turso", "pebble", "zvec", "sqlite", "golang", "version", "license"}},
	}
	matched := false
	for _, sk := range sectionKeywords {
		hit := strings.Contains(sk.id, q)
		if !hit {
			for _, tok := range sk.tokens {
				if strings.Contains(tok, q) || strings.Contains(q, tok) {
					hit = true
					break
				}
			}
		}
		if !hit {
			for _, k := range sk.keys {
				if strings.Contains(strings.ToLower(i18n.T(k)), q) {
					hit = true
					break
				}
			}
		}
		if hit {
			matched = true
			m.renderSettingsSectionByID(c, p, secRad, secBg, sk.id, inDrawer)
		}
	}
	return matched
}

// =========================================================================
// 分区 1：常规与布局
// =========================================================================

func (m *Controller) renderSettingsSectionGeneral(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color, inDrawer bool) {
	cfg := m.cfg()
	curLayout := cfg.NormalizedSettingsLayout()
	ui.Column(c).Gap(8).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_layout_title"), i18n.T("t_settings_layout_hint"))
		opts := []struct {
			id       string
			icon     *ui.SVG
			titleKey string
			descKey  string
		}{
			{appcfg.SettingsLayoutPage, uikit.IconFocus, "t_settings_layout_page_title", "t_settings_layout_page_desc"},
			{appcfg.SettingsLayoutDrawer, uikit.IconSidebar, "t_settings_layout_drawer_title", "t_settings_layout_drawer_desc"},
		}
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
			for _, opt := range opts {
				optCopy := opt
				active := curLayout == optCopy.id
				card := ui.ButtonBase(c.Key("set-layout-"+optCopy.id)).Grow(1).MinWidth(200).Padding(9, 11).Radius(p.ControlRadius).
					Justify(ui.Start).AlignItems(ui.Start).Cursor(ui.CursorPointer).Label(i18n.T(optCopy.titleKey))
				if active {
					card.Background(p.AccentSoft).Border(1.5, p.Accent)
				} else if card.Hovered() {
					card.Background(p.SurfaceSub).Border(1, p.BorderStrong)
				} else {
					card.Background(p.Canvas).Border(1, p.Border)
				}
				card.Children(func() {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							fg, ic := p.Text, p.TextMuted
							if active {
								fg, ic = p.Accent, p.Accent
							}
							ui.Icon(c, optCopy.icon).Size(13.5, 13.5).TextColor(ic).Shrink(0)
							ui.Text(c, i18n.T(optCopy.titleKey)).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(fg).Grow(1).SingleLine()
							if active {
								uikit.RenderTinyTag(c, p, p.Card, p.Accent, i18n.T("t_heatmap_role_current_badge"))
							}
						})
						ui.Text(c, i18n.T(optCopy.descKey)).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
					})
				})
				if card.Clicked() {
					m.setSettingsLayout(optCopy.id)
				}
			}
		})
	})

	// 界面语言与时区
	ui.Column(c).Gap(10).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		activeInfo := i18n.InfoFor(m.effectiveLocale())
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconGlobe).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_settings_lang_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
			ui.Text(c, i18n.Tf("t_settings_lang_current_hint", i18n.Args{"lang": activeInfo.NativeName})).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
		})
		cfgLang := cfg.NormalizedLanguage()
		ui.Row(c).Gap(5).Wrap().Children(func() {
			if uikit.RenderToggleChip(c, p, "set-lang-auto", i18n.T("t_settings_lang_follow_system"), cfgLang == "auto") {
				m.setLanguage("auto")
			}
			for _, loc := range i18n.SupportedLocales {
				if uikit.RenderToggleChip(c, p, "set-lang-"+loc.Tag, loc.NativeName, cfgLang == loc.Tag) {
					m.setLanguage(loc.Tag)
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_tz_title"), m.timeZoneBadge(time.Now()))
		curTZ := cfg.NormalizedTimeZone()
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, tz := range []struct {
				val      string
				labelKey string
			}{
				{"local", "t_settings_tz_local"},
				{"Asia/Shanghai", "t_settings_tz_beijing"},
				{"UTC", "t_settings_tz_utc"},
			} {
				if uikit.RenderToggleChip(c, p, "set-tz-"+tz.val, i18n.T(tz.labelKey), curTZ == tz.val) {
					val := tz.val
					m.updateConfig(func(c *appcfg.Config) { c.TimeZone = val })
					m.saveConfigAsync()
				}
			}
		})
	})

	// 启动窗口大小与记忆位置
	ui.Column(c).Gap(9).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_window_title"), i18n.Tf("t_settings_window_preset_hint", i18n.Args{
			"w": cfg.EffectiveWindowWidth(),
			"h": cfg.EffectiveWindowHeight(),
		}))
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, wp := range startupWindowPresets {
				active := !cfg.StartMaximized && cfg.EffectiveWindowWidth() == wp.W && cfg.EffectiveWindowHeight() == wp.H
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("winp-%dx%d", wp.W, wp.H), i18n.T(wp.LabelKey), active) {
					w, h := wp.W, wp.H
					m.updateConfig(func(c *appcfg.Config) {
						c.WindowWidth = w
						c.WindowHeight = h
						c.StartMaximized = false
					})
					m.syncWindowSizeInputs()
					m.saveConfigAsync()
				}
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_settings_window_width_short")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			ui.Box(c).Width(74).Children(func() {
				uikit.RenderStyledInput(c, p, "set-win-w", &m.winWidthInput, "1280", i18n.T("t_settings_window_width_a11y"), false)
			})
			ui.Text(c, "×").FontSize(p.FS(12)).TextColor(p.TextMuted)
			ui.Text(c, i18n.T("t_settings_window_height_short")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			ui.Box(c).Width(74).Children(func() {
				uikit.RenderStyledInput(c, p, "set-win-h", &m.winHeightInput, "800", i18n.T("t_settings_window_height_a11y"), false)
			})
			if uikit.RenderPillButton(c, p, "win-apply-now", uikit.IconCheck, i18n.T("t_settings_window_apply_size"), true) {
				m.commitWindowSizeInputs(true)
			}
			if uikit.RenderPillButton(c, p, "win-read-cur", nil, i18n.T("t_settings_window_read_current"), false) {
				m.captureCurrentWindowSize()
			}
		})
		startMax := cfg.StartMaximized
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_window_start_maximized")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-win-max"), &startMax).Label(i18n.T("t_settings_window_start_maximized_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.StartMaximized = startMax })
				m.saveConfigAsync()
			}
		})
		remBounds := cfg.RememberWindowBounds
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_settings_window_remember_bounds")).FontSize(p.FS(12)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_settings_window_remember_bounds_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			if ui.Switch(c.Key("set-win-rem"), &remBounds).Label(i18n.T("t_settings_window_remember_bounds_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) {
					c.RememberWindowBounds = remBounds
					if !remBounds {
						c.LastWindowX = 0
						c.LastWindowY = 0
						c.LastWindowWidth = 0
						c.LastWindowHeight = 0
						c.HasLastWindowPos = false
						c.LastWindowMaximized = false
					}
				})
				m.saveConfigAsync()
			}
		})
	})

	// 用户角色画像与功能热力图入口
	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_role_heatmap_title"), i18n.T("t_settings_role_heatmap_hint"))
		curRole := cfg.NormalizedUserRole()
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, rd := range allUserRoles {
				if uikit.RenderToggleChip(c, p, "set-role-"+rd.ID, i18n.T(rd.TitleKey), curRole == rd.ID) {
					m.applyUserRole(rd.ID, false)
				}
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			if uikit.RenderPillButton(c, p, "set-open-hm", uikit.IconMonitor, i18n.T("t_settings_open_heatmap"), false) {
				if inDrawer {
					m.settingsDrawerFilter = "heatmap"
				} else {
					m.settingsSection = "heatmap"
					if m.host != nil {
						m.host.SetQuery("")
					}
				}
			}
			if uikit.RenderPillButton(c, p, "set-open-role-modal", uikit.IconSparkle, i18n.T("t_heatmap_feat_role_select"), false) {
				m.OpenRoleOnboarding()
			}
		})
	})
}

// =========================================================================
// 分区 2：外观与字体
// =========================================================================

func (m *Controller) renderSettingsSectionAppearance(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color) {
	m.ensureSystemFontsLoaded(false)
	cfg := m.cfg()

	// 外观日夜模式 + 主题亮度
	ui.Column(c).Gap(10).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_appearance_title"), i18n.T("t_settings_appearance_hint"))
		ui.Row(c).Gap(6).Wrap().Children(func() {
			for _, mode := range []struct {
				val      appcfg.AppearanceMode
				labelKey string
			}{
				{appcfg.AppearanceSystem, "t_settings_appearance_system"},
				{appcfg.AppearanceLight, "t_settings_appearance_light"},
				{appcfg.AppearanceDark, "t_settings_appearance_dark"},
			} {
				if uikit.RenderToggleChip(c, p, "set-th-"+string(mode.val), i18n.T(mode.labelKey), cfg.Appearance() == mode.val) {
					v := string(mode.val)
					m.updateConfig(func(c *appcfg.Config) { c.Theme = v })
					m.saveConfigAsync()
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		curBright := cfg.EffectiveThemeBrightness()
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, i18n.T("t_settings_brightness_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%d%%", curBright))
			if curBright != appcfg.DefaultThemeBrightness {
				if uikit.RenderToggleChip(c, p, "bright-reset", i18n.T("t_common_reset"), false) {
					m.updateConfig(func(c *appcfg.Config) { c.ThemeBrightness = appcfg.DefaultThemeBrightness })
					m.saveConfigAsync()
				}
			}
		})
		brightVal := float64(curBright)
		if ui.Slider(c.Key("set-bright-slider"), &brightVal, float64(appcfg.MinThemeBrightness), float64(appcfg.MaxThemeBrightness)).
			FillWidth().Label(i18n.T("t_settings_brightness_title")).Changed() {
			next := appcfg.ClampThemeBrightness(int(math.Round(brightVal)))
			if next != curBright {
				m.updateConfig(func(c *appcfg.Config) { c.ThemeBrightness = next })
				m.saveConfigAsync()
			}
		}
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, bp := range []struct {
				val      int
				labelKey string
			}{
				{80, "t_settings_brightness_dim"},
				{90, "t_settings_brightness_soft"},
				{100, "t_settings_brightness_standard"},
				{112, "t_settings_brightness_bright"},
				{125, "t_settings_brightness_vivid"},
			} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("bp-%d", bp.val), i18n.T(bp.labelKey), curBright == bp.val) {
					val := bp.val
					m.updateConfig(func(c *appcfg.Config) { c.ThemeBrightness = val })
					m.saveConfigAsync()
				}
			}
		})
	})

	// 17 套主题预设
	activePreset := cfg.NormalizedThemePreset()
	ui.Column(c).Gap(9).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_theme_title"), i18n.Tf("t_settings_theme_current_hint", i18n.Args{
			"name": uikit.ThemePresetName(activePreset),
			"hint": uikit.ThemePresetHint(activePreset),
		}))
		for _, grpID := range uikit.ThemePresetGroups {
			ui.Column(c).Gap(5).Children(func() {
				ui.Text(c, uikit.ThemeGroupLabel(grpID)).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted)
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for _, meta := range uikit.AllThemePresets {
						if meta.GroupID != grpID {
							continue
						}
						if m.renderThemeSwatchChip(c, p, meta, activePreset == meta.ID) {
							id := meta.ID
							m.updateConfig(func(c *appcfg.Config) { c.ThemePreset = id })
							m.saveConfigAsync()
						}
					}
				})
			})
		}
	})

	// 文件与文件夹图标风格
	curIconPack := m.effectiveFileIconPack()
	ui.Column(c).Gap(8).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_fileicons_title"), i18n.T("t_settings_fileicons_hint"))
		previewIDs := []string{"folder_src_open", "folder_config", "go", "typescript", "vue", "package_json", "docker"}
		packs := []struct {
			id       uikit.FileIconPackID
			titleKey string
			descKey  string
		}{
			{uikit.FileIconPackMaterial, "t_settings_fileicons_material_title", "t_settings_fileicons_material_desc"},
			{uikit.FileIconPackCatppuccin, "t_settings_fileicons_catppuccin_title", "t_settings_fileicons_catppuccin_desc"},
		}
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
			for _, pk := range packs {
				pkCopy := pk
				active := curIconPack == pkCopy.id
				card := ui.ButtonBase(c.Key("set-ficon-"+string(pkCopy.id))).Grow(1).MinWidth(200).Padding(9, 10).Radius(p.ControlRadius).
					Justify(ui.Start).AlignItems(ui.Start).Cursor(ui.CursorPointer).Label(i18n.T(pkCopy.titleKey))
				if active {
					card.Background(p.AccentSoft).Border(1.5, p.Accent)
				} else if card.Hovered() {
					card.Background(p.SurfaceSub).Border(1, p.BorderStrong)
				} else {
					card.Background(p.Canvas).Border(1, p.Border)
				}
				card.Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							fg := p.Text
							if active {
								fg = p.Accent
							}
							ui.Text(c, i18n.T(pkCopy.titleKey)).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(fg).Grow(1).SingleLine()
							if active {
								uikit.RenderTinyTag(c, p, p.Card, p.Accent, i18n.T("t_heatmap_role_current_badge"))
							}
						})
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							for _, id := range previewIDs {
								if svg := uikit.LoadEmbeddedFileIconSVG(pkCopy.id, p.Dark, id); svg != nil {
									ui.Image(c, svg).Size(15, 15).Shrink(0)
								}
							}
						})
						ui.Text(c, i18n.T(pkCopy.descKey)).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
					})
				})
				if card.Clicked() {
					id := string(pkCopy.id)
					m.updateConfig(func(c *appcfg.Config) { c.FileIconTheme = id })
					m.saveConfigAsync()
					m.trackFeature(telemetry.CategorySwitch, "settings.file_icon_theme", "settings", map[string]string{"pack": id})
				}
			}
		})
	})

	// 全局缩放、字号、界面字体与等宽代码字体
	ui.Column(c).Gap(10).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		curScale := cfg.EffectiveUIScale()
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, i18n.T("t_settings_scale_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
			ui.Text(c, "Ctrl +/-/0").FontSize(p.FS(10)).TextColor(p.TextMuted)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%d%%", curScale))
			if curScale != appcfg.DefaultUIScale {
				if uikit.RenderToggleChip(c, p, "scale-reset", i18n.T("t_common_reset"), false) {
					m.updateConfig(func(c *appcfg.Config) { c.UIScale = appcfg.DefaultUIScale })
					m.saveConfigAsync()
				}
			}
		})
		scaleVal := float64(curScale)
		if ui.Slider(c.Key("set-scale-slider"), &scaleVal, float64(appcfg.MinUIScale), float64(appcfg.MaxUIScale)).
			FillWidth().Label(i18n.T("t_settings_scale_a11y")).Changed() {
			next := appcfg.ClampUIScale(int(math.Round(scaleVal)))
			if next != curScale {
				m.updateConfig(func(c *appcfg.Config) { c.UIScale = next })
				m.saveConfigAsync()
			}
		}
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, sp := range []int{85, 95, 100, 110, 125, 140} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("sc-%d", sp), fmt.Sprintf("%d%%", sp), curScale == sp) {
					val := sp
					m.updateConfig(func(c *appcfg.Config) { c.UIScale = val })
					m.saveConfigAsync()
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		curFS := cfg.EffectiveFontSize()
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, i18n.T("t_settings_fontsize_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%d px", curFS))
			if curFS != appcfg.DefaultFontSize {
				if uikit.RenderToggleChip(c, p, "fs-reset", i18n.T("t_common_reset"), false) {
					m.updateConfig(func(c *appcfg.Config) { c.FontSize = appcfg.DefaultFontSize })
					m.saveConfigAsync()
				}
			}
		})
		fsVal := float64(curFS)
		if ui.Slider(c.Key("set-fs-slider"), &fsVal, float64(appcfg.MinFontSize), float64(appcfg.MaxFontSize)).
			FillWidth().Label(i18n.T("t_settings_fontsize_title")).Changed() {
			next := appcfg.ClampFontSize(int(math.Round(fsVal)))
			if next != curFS {
				m.updateConfig(func(c *appcfg.Config) { c.FontSize = next })
				m.saveConfigAsync()
			}
		}
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, sz := range []int{12, 13, 14, 15, 16, 18} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("fs-%d", sz), fmt.Sprintf("%dpx", sz), curFS == sz) {
					val := sz
					m.updateConfig(func(c *appcfg.Config) { c.FontSize = val })
					m.saveConfigAsync()
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		sysFontCount := len(m.systemFonts)
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_uifont_title"), i18n.T("t_settings_uifont_hint"))
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, fs := range uikit.AllFontStyles {
				if uikit.RenderToggleChip(c, p, "set-font-"+string(fs), uikit.FontStyleLabel(fs), cfg.NormalizedFontStyle() == fs && strings.TrimSpace(cfg.CustomFontFamily) == "") {
					val := string(fs)
					m.updateConfig(func(c *appcfg.Config) {
						c.FontStyle = val
						c.CustomFontFamily = ""
					})
					m.saveConfigAsync()
				}
			}
		})
		customFont := cfg.CustomFontFamily
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Children(func() {
				uikit.RenderStyledInput(c, p, "set-custom-font", &customFont, i18n.T("t_settings_uifont_custom_placeholder"), i18n.T("t_settings_uifont_custom_a11y"), false)
			})
			uiPickLbl := i18n.Tf("t_settings_font_picker_btn", i18n.Args{"count": sysFontCount})
			if m.settingsUIFontPickerOpen {
				uiPickLbl = i18n.T("t_settings_font_picker_collapse")
			}
			if uikit.RenderPillButton(c, p, "toggle-uifont-picker", uikit.IconChevronDown, uiPickLbl, m.settingsUIFontPickerOpen) {
				m.settingsUIFontPickerOpen = !m.settingsUIFontPickerOpen
				if m.settingsUIFontPickerOpen {
					m.ensureSystemFontsLoaded(false)
				}
			}
			if uikit.RenderPillButton(c, p, "open-uifont-modal", uikit.IconFocus, i18n.T("t_settings_uifont_title"), false) {
				m.OpenUIFontPickerModal()
			}
			if strings.TrimSpace(customFont) != "" {
				if uikit.RenderPillButton(c, p, "clr-custom-font", nil, i18n.T("t_common_clear"), false) {
					customFont = ""
				}
			}
		})
		if customFont != cfg.CustomFontFamily {
			val := customFont
			m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = val })
			m.saveConfigAsync()
		}
		if m.settingsUIFontPickerOpen {
			m.renderSystemFontPickerBody(
				c, p, "uifont",
				termkit.PrimaryFontName(cfg.CustomFontFamily),
				&m.settingsUIFontSearch,
				&m.settingsUIFontOnlyMono,
				&m.settingsUIFontList,
				false,
				func(family string) {
					m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = family })
					m.saveConfigAsync()
				},
			)
		}
		m.renderFontWeightSelector(
			c, p, "ui-fw",
			i18n.T("t_settings_uifont_weight_title"),
			cfg.EffectiveFontWeight(),
			func(w int) {
				m.updateConfig(func(c *appcfg.Config) { c.FontWeight = w })
				m.saveConfigAsync()
			},
		)

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_monofont_title"), i18n.T("t_settings_monofont_hint"))
		ui.Row(c).Gap(5).Wrap().Children(func() {
			curMono := strings.TrimSpace(cfg.MonoFontFamily)
			for _, mp := range uikit.UIMonoFontPresets {
				if uikit.RenderToggleChip(c, p, "mono-"+mp.ID, mp.DisplayLabel(), strings.EqualFold(curMono, mp.Family)) {
					fam := mp.Family
					m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = fam })
					m.saveConfigAsync()
				}
			}
		})
		monoFont := cfg.MonoFontFamily
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Children(func() {
				uikit.RenderStyledInput(c, p, "set-mono-font", &monoFont, i18n.T("t_settings_monofont_custom_placeholder"), i18n.T("t_settings_monofont_custom_a11y"), false)
			})
			monoPickLbl := i18n.Tf("t_settings_font_picker_btn", i18n.Args{"count": sysFontCount})
			if m.settingsMonoFontPickerOpen {
				monoPickLbl = i18n.T("t_settings_font_picker_collapse")
			}
			if uikit.RenderPillButton(c, p, "toggle-monofont-picker", uikit.IconChevronDown, monoPickLbl, m.settingsMonoFontPickerOpen) {
				m.settingsMonoFontPickerOpen = !m.settingsMonoFontPickerOpen
				if m.settingsMonoFontPickerOpen {
					m.ensureSystemFontsLoaded(false)
				}
			}
			if uikit.RenderPillButton(c, p, "open-monofont-modal", uikit.IconFocus, i18n.T("t_settings_monofont_title"), false) {
				m.OpenMonoFontPickerModal()
			}
			if strings.TrimSpace(monoFont) != "" {
				if uikit.RenderPillButton(c, p, "clr-mono-font", nil, i18n.T("t_common_clear"), false) {
					monoFont = ""
				}
			}
			if uikit.RenderPillButton(c, p, "sync-mono-term", nil, i18n.T("t_settings_monofont_sync_terminal"), false) {
				targetTermFont := strings.TrimSpace(monoFont)
				if targetTermFont == "" {
					targetTermFont = termkit.PrimaryFontName(uikit.EffectiveMonoFontFamily(""))
				}
				fw := cfg.EffectiveMonoFontWeight()
				m.updateConfig(func(c *appcfg.Config) {
					c.Terminal.FontFamily = targetTermFont
					c.Terminal.FontWeight = fw
				})
				m.saveConfigAsync()
				m.pushToast(i18n.T("t_settings_monofont_sync_toast_title"), fmt.Sprintf("%s (%d)", targetTermFont, fw), "success")
			}
		})
		if monoFont != cfg.MonoFontFamily {
			val := monoFont
			m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = val })
			m.saveConfigAsync()
		}
		if m.settingsMonoFontPickerOpen {
			m.renderSystemFontPickerBody(
				c, p, "monofont",
				termkit.PrimaryFontName(cfg.MonoFontFamily),
				&m.settingsMonoFontSearch,
				&m.settingsMonoFontOnlyMono,
				&m.settingsMonoFontList,
				true,
				func(family string) {
					m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = family })
					m.saveConfigAsync()
				},
			)
		}
		m.renderFontWeightSelector(
			c, p, "mono-fw",
			i18n.T("t_settings_monofont_weight_title"),
			cfg.EffectiveMonoFontWeight(),
			func(w int) {
				m.updateConfig(func(c *appcfg.Config) { c.MonoFontWeight = w })
				m.saveConfigAsync()
			},
		)
	})
}

func (m *Controller) renderFontWeightSelector(c *ui.Context, p uikit.Palette, keyPrefix, title string, curWeight int, onChange func(w int)) {
	ui.Column(c.Key(keyPrefix + "-wrap")).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, title).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", curWeight))
			if curWeight != appcfg.DefaultFontWeight {
				if uikit.RenderToggleChip(c, p, keyPrefix+"-reset", i18n.T("t_common_reset"), false) {
					onChange(appcfg.DefaultFontWeight)
				}
			}
		})
		fwVal := float64(curWeight)
		if fwVal < 200 {
			fwVal = 200
		}
		if fwVal > 700 {
			fwVal = 700
		}
		if ui.Slider(c.Key(keyPrefix+"-slider"), &fwVal, 200, 700).
			FillWidth().Label(title).Changed() {
			snapped := int(math.Round(fwVal/50.0)) * 50
			next := appcfg.ClampFontWeight(snapped)
			if next != curWeight {
				onChange(next)
			}
		}
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, w := range []struct {
				val      int
				labelKey string
			}{
				{300, "t_terminal_font_weight_300"},
				{400, "t_terminal_font_weight_400"},
				{500, "t_terminal_font_weight_500"},
				{600, "t_terminal_font_weight_600"},
				{700, "t_terminal_font_weight_700"},
			} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("%s-%d", keyPrefix, w.val), i18n.T(w.labelKey), curWeight == w.val) {
					onChange(w.val)
				}
			}
		})
	})
}

func (m *Controller) renderSystemFontPickerBody(
	c *ui.Context,
	p uikit.Palette,
	idPrefix string,
	activePrimary string,
	search *string,
	onlyMono *bool,
	listState *ui.ListState,
	isCodeFont bool,
	onPick func(family string),
) {
	m.ensureSystemFontsLoaded(false)
	allFonts := m.systemFonts
	monoCount := 0
	for _, f := range allFonts {
		if f.Monospace {
			monoCount++
		}
	}

	q := strings.TrimSpace(*search)
	filtered := make([]termkit.SystemFont, 0, len(allFonts))
	for _, f := range allFonts {
		if *onlyMono && !f.Monospace {
			continue
		}
		if q != "" && !f.MatchesQuery(q) {
			continue
		}
		filtered = append(filtered, f)
	}

	ui.Column(c.Key("set-fp-"+idPrefix)).FillWidth().Padding(10).Gap(8).Radius(10).
		Background(p.Canvas).Border(1, p.BorderStrong).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			if isCodeFont {
				if uikit.RenderToggleChip(c, p, idPrefix+"-flt-mono", i18n.Tf("t_terminal_font_filter_mono", i18n.Args{"count": monoCount}), *onlyMono) {
					*onlyMono = true
				}
				if uikit.RenderToggleChip(c, p, idPrefix+"-flt-all", i18n.Tf("t_terminal_font_filter_all", i18n.Args{"count": len(allFonts)}), !*onlyMono) {
					*onlyMono = false
				}
			} else {
				if uikit.RenderToggleChip(c, p, idPrefix+"-flt-all", i18n.Tf("t_terminal_font_filter_all", i18n.Args{"count": len(allFonts)}), !*onlyMono) {
					*onlyMono = false
				}
				if uikit.RenderToggleChip(c, p, idPrefix+"-flt-mono", i18n.Tf("t_terminal_font_filter_mono", i18n.Args{"count": monoCount}), *onlyMono) {
					*onlyMono = true
				}
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, idPrefix+"-rescan", uikit.IconRefresh, i18n.T("t_settings_font_picker_rescan"), false) {
				m.ensureSystemFontsLoaded(true)
			}
		})

		ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(7).
			Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
			ui.TextInputBase(c.Key(idPrefix+"-search"), search).
				Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).
				Placeholder(i18n.T("t_settings_font_picker_search_placeholder")).
				Label(i18n.T("t_terminal_font_search_label"))
			if *search != "" {
				clr := ui.ButtonBase(c.Key(idPrefix+"-search-clr")).Size(16, 16).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_clear"))
				clr.Children(func() { ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted) })
				if clr.Clicked() {
					*search = ""
				}
			}
		})

		if m.fontsLoading && len(filtered) == 0 {
			ui.Box(c).FillWidth().Height(72).Center().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
			return
		}
		if len(filtered) == 0 {
			ui.Box(c).FillWidth().Height(72).Center().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_no_match")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
			return
		}

		locale := m.effectiveLocale()
		uiStyle := m.cfg().NormalizedFontStyle()
		previewSample := i18n.T("t_settings_uifont_preview_sample")
		if isCodeFont {
			previewSample = i18n.T("t_terminal_font_preview_sample")
		}

		ui.Box(c).FillWidth().Height(236).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Clip().Children(func() {
			ui.List(c.Key(idPrefix+"-list"), listState, len(filtered), func(i int) {
				f := filtered[i]
				selected := activePrimary != "" && (strings.EqualFold(activePrimary, f.Family) || (f.DisplayName != "" && strings.EqualFold(activePrimary, f.DisplayName)))
				row := ui.ButtonBase(c.Key(idPrefix+"-it-"+f.Family)).FillWidth().Padding(7, 10).Radius(7).
					Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(f.Label())
				if selected {
					row.Background(p.CardSelected).Border(1, p.AccentBorder)
				} else if row.Hovered() {
					row.Background(p.CardHover).Border(1, p.BorderStrong)
				} else {
					row.Background(p.Card).Border(1, p.Border)
				}
				previewStack := uikit.EffectiveUIFontFamilyForLocale(uiStyle, f.Family, locale)
				if isCodeFont {
					previewStack = uikit.EffectiveMonoFontFamily(f.Family)
				}
				row.Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, f.Label()).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
							if f.Monospace {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_terminal_font_badge_mono"))
							}
							if selected {
								ui.Icon(c, uikit.IconCheck).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
							}
						})
						previewWeight := p.FW(400)
						if isCodeFont {
							previewWeight = p.MonoWeight()
						}
						txt := ui.Text(c, previewSample).Font(previewStack).FontWeight(previewWeight).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).SingleLine()
						if isCodeFont {
							txt.Direction(ui.LeftToRight)
						}
					})
				})
				if row.Clicked() {
					onPick(f.Family)
				}
			}).Fill().Padding(6).Gap(4)
		})
	})
}

func (m *Controller) renderUIFontPickerModal(c *ui.Context, p uikit.Palette) {
	if !m.settingsUIFontModalOpen {
		return
	}
	cfg := m.cfg()
	m.renderFontPickerModalShell(c, p, "ui-font-modal", i18n.T("t_settings_uifont_title"), func() {
		m.settingsUIFontModalOpen = false
	}, func() {
		m.renderSystemFontPickerBody(
			c, p, "uifont-modal",
			termkit.PrimaryFontName(cfg.CustomFontFamily),
			&m.settingsUIFontSearch,
			&m.settingsUIFontOnlyMono,
			&m.settingsUIFontModalList,
			false,
			func(family string) {
				m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = family })
				m.saveConfigAsync()
				m.settingsUIFontModalOpen = false
			},
		)
	})
}

func (m *Controller) renderMonoFontPickerModal(c *ui.Context, p uikit.Palette) {
	if !m.settingsMonoFontModalOpen {
		return
	}
	cfg := m.cfg()
	m.renderFontPickerModalShell(c, p, "mono-font-modal", i18n.T("t_settings_monofont_title"), func() {
		m.settingsMonoFontModalOpen = false
	}, func() {
		m.renderSystemFontPickerBody(
			c, p, "monofont-modal",
			termkit.PrimaryFontName(cfg.MonoFontFamily),
			&m.settingsMonoFontSearch,
			&m.settingsMonoFontOnlyMono,
			&m.settingsMonoFontModalList,
			true,
			func(family string) {
				m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = family })
				m.saveConfigAsync()
				m.settingsMonoFontModalOpen = false
			},
		)
	})
}

func (m *Controller) renderFontPickerModalShell(c *ui.Context, p uikit.Palette, key, title string, onClose func(), body func()) {
	winW, _ := c.Size()
	modalW := float32(560)
	if winW > 0 && winW-32 < modalW {
		modalW = max(340, winW-32)
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key(key+"-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(48).Children(func() {
			back := ui.Box(c.Key(key+"-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				onClose()
			}
			card := ui.Column(c.Key(key+"-card")).Width(modalW).MaxWidth(modalW).Padding(16).Gap(12).
				ZIndex(2).Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
			uikit.StyleFloatingPanel(card, p, 14, false)
			card.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconPalette).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
					if uikit.RenderIconButton(c, p, key+"-close", uikit.IconClose, i18n.T("t_common_close_esc"), false) {
						onClose()
					}
				})
				body()
				ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
					if uikit.RenderPillButton(c, p, key+"-done", uikit.IconCheck, i18n.T("t_common_close"), false) {
						onClose()
					}
				})
			})
		})
	})
}

// =========================================================================
// 分区 3：终端与环境
// =========================================================================

func (m *Controller) renderSettingsSectionTerminal(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color) {
	cfg := m.cfg()
	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_scan_title"), "")
		incWSL := cfg.IncludeWSL
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_scan_include_wsl")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-wsl"), &incWSL).Label(i18n.T("t_settings_scan_include_wsl_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.IncludeWSL = incWSL })
				m.saveConfigAsync()
				if m.host != nil {
					m.host.RefreshAll()
				}
			}
		})
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_settings_scan_terminal_mode")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			ui.Row(c).Gap(4).Children(func() {
				for _, tp := range []struct {
					val      string
					labelKey string
				}{
					{"embedded", "t_settings_scan_term_embedded"},
					{"wt", "t_settings_scan_term_wt"},
					{"pwsh", "t_settings_scan_term_pwsh"},
				} {
					active := cfg.TerminalProfile == tp.val || (tp.val == "embedded" && cfg.PreferEmbeddedTerminal())
					if uikit.RenderToggleChip(c, p, "tp-"+tp.val, i18n.T(tp.labelKey), active) {
						val := tp.val
						m.updateConfig(func(c *appcfg.Config) { c.TerminalProfile = val })
						m.saveConfigAsync()
					}
				}
			})
		})
	})

	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_terminal_title"), "")
		ui.Text(c, i18n.Tf("t_settings_terminal_summary", i18n.Args{
			"theme":  firstNonEmpty(cfg.Terminal.ThemePreset, "auto"),
			"font":   firstNonEmpty(cfg.Terminal.FontFamily, "Cascadia Code"),
			"size":   fmt.Sprintf("%.1f", cfg.Terminal.FontSize),
			"weight": cfg.Terminal.FontWeight,
			"lh":     fmt.Sprintf("%.2f", cfg.Terminal.LineHeight),
		})).FontSize(p.FS(11)).TextColor(p.TextSecondary)
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if uikit.RenderPrimaryAction(c, p, "set-open-term-ws", uikit.IconTerminal, i18n.T("t_settings_terminal_open_center")) {
				if m.host != nil {
					m.host.Navigate(host.ModuleTerminal, "appearance")
				}
			}
			if uikit.RenderPillButton(c, p, "set-term-fonts-modal", uikit.IconCode, i18n.T("t_settings_terminal_pick_fonts"), false) {
				m.OpenMonoFontPickerModal()
			}
		})
		reuseWT := cfg.Terminal.ReuseWTWindow
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_terminal_reuse_wt")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-wt-reuse"), &reuseWT).Label(i18n.T("t_settings_terminal_reuse_wt_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.Terminal.ReuseWTWindow = reuseWT })
				m.saveConfigAsync()
			}
		})
	})
}

// =========================================================================
// 分区 4：网关与桌面
// =========================================================================

func (m *Controller) renderSettingsSectionGateway(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color) {
	cfg := m.cfg()
	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_gateway_title"), i18n.T("t_settings_gateway_hint"))
		gwAddr := cfg.Gateway.ListenAddr
		uikit.RenderStyledInput(c, p, "set-gwaddr", &gwAddr, i18n.T("t_settings_gateway_listen_placeholder"), i18n.T("t_settings_gateway_listen_a11y"), false)
		if gwAddr != cfg.Gateway.ListenAddr {
			val := gwAddr
			m.updateConfig(func(c *appcfg.Config) { c.Gateway.ListenAddr = val })
			m.saveConfigAsync()
		}
		if cfg.IsGatewayExposedAddr() && !cfg.Gateway.RequireAuth {
			ui.Row(c).Padding(6, 9).Radius(7).Gap(6).AlignItems(ui.Center).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Warning).Shrink(0)
				ui.Text(c, i18n.T("t_settings_gateway_exposed_warning")).FontSize(p.FS(10.5)).TextColor(p.Warning).Grow(1)
			})
		}
		reqAuth := cfg.Gateway.RequireAuth
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_settings_gateway_enable_auth")).FontSize(p.FS(12)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_settings_gateway_enable_auth_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			if ui.Switch(c.Key("set-gw-auth"), &reqAuth).Label(i18n.T("t_settings_gateway_enable_auth_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) {
					c.Gateway.RequireAuth = reqAuth
					if reqAuth && strings.TrimSpace(c.Gateway.AuthToken) == "" {
						c.Gateway.AuthToken = generateGatewayAuthToken()
					}
				})
				m.reloadGatewayPort()
				m.saveConfigAsync()
			}
		})
		if cfg.Gateway.RequireAuth {
			tok := cfg.Gateway.AuthToken
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					uikit.RenderStyledInput(c, p, "set-gw-tok", &tok, "adk_...", i18n.T("t_settings_gateway_api_key_a11y"), false)
				})
				if uikit.RenderPillButton(c, p, "gen-gw-tok", uikit.IconRefresh, i18n.T("t_settings_gateway_generate"), false) {
					tok = generateGatewayAuthToken()
				}
				if strings.TrimSpace(tok) != "" {
					uikit.RenderCopyIconButton(c, p, "cp-gw-tok", i18n.T("t_settings_gateway_api_key_a11y"), tok, m.copyToClipboard)
				}
			})
			if tok != cfg.Gateway.AuthToken {
				val := tok
				m.updateConfig(func(c *appcfg.Config) { c.Gateway.AuthToken = val })
				m.reloadGatewayPort()
				m.saveConfigAsync()
			}
		}
		curTimeout := cfg.Gateway.DefaultTimeoutSec
		if curTimeout <= 0 {
			curTimeout = 180
		}
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_settings_gateway_timeout")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, sec := range []int{60, 120, 180, 300, 600} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-gw-to-%d", sec), fmt.Sprintf("%ds", sec), curTimeout == sec) {
					val := sec
					m.updateConfig(func(c *appcfg.Config) { c.Gateway.DefaultTimeoutSec = val })
					m.reloadGatewayPort()
					m.saveConfigAsync()
				}
			}
		})
		logBodies := cfg.Gateway.LogBodies
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_settings_gateway_log_bodies")).FontSize(p.FS(12)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_settings_gateway_log_bodies_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			if ui.Switch(c.Key("set-gw-log-bodies"), &logBodies).Label(i18n.T("t_settings_gateway_log_bodies")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.Gateway.LogBodies = logBodies })
				m.reloadGatewayPort()
				m.saveConfigAsync()
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		curMaxSnaps := cfg.EffectiveMaxSnapshots()
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_settings_snapshots_max_title")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, n := range []int{5, 10, 20, 30, 50} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-max-snap-%d", n), fmt.Sprintf("%d", n), curMaxSnaps == n) {
					val := n
					m.updateConfig(func(c *appcfg.Config) { c.MaxSnapshots = val })
					m.saveConfigAsync()
				}
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tf("t_settings_gateway_max_snapshots", i18n.Args{"count": curMaxSnaps})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted)
		})
	})

	// 桌面集成（托盘、通知、开机自启、防休眠、全局快捷键）
	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_desktop_title"), "")
		enTray := cfg.EnableTray
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_desktop_enable_tray")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-tray"), &enTray).Label(i18n.T("t_settings_desktop_enable_tray_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.EnableTray = enTray })
				m.saveConfigAsync()
			}
		})
		closeTray := cfg.CloseToTray
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_desktop_close_to_tray")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-close-tray"), &closeTray).Label(i18n.T("t_settings_desktop_close_to_tray_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.CloseToTray = closeTray })
				m.saveConfigAsync()
			}
		})
		notifyDesk := cfg.NotifyDesktop
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_term_alert_cfg_desktop")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-notify-desktop"), &notifyDesk).Label(i18n.T("t_term_alert_cfg_desktop")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.NotifyDesktop = notifyDesk })
				m.saveConfigAsync()
			}
		})
		if !m.autoStartChecked && !m.autoStartBusy {
			m.refreshAutoStartStateAsync()
		}
		autoOn := m.autoStartEnabled
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_shell_autostart_label")).FontSize(p.FS(12)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_shell_autostart_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			if ui.Switch(c.Key("set-autostart"), &autoOn).Label(i18n.T("t_shell_autostart_label")).Changed() {
				m.setAppAutoStartOnLogin(autoOn)
			}
		})
		ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_shell_awake_section_mode")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			curAwake := cfg.NormalizedAwakeMode()
			for _, am := range []struct {
				id       string
				labelKey string
			}{
				{appcfg.AwakeModeOff, "t_shell_awake_mode_off"},
				{appcfg.AwakeModeSmart, "t_shell_awake_mode_smart"},
				{appcfg.AwakeModeAlways, "t_shell_awake_mode_always"},
			} {
				if uikit.RenderToggleChip(c, p, "set-awake-"+am.id, i18n.T(am.labelKey), curAwake == am.id) {
					m.setAwakeMode(am.id)
				}
			}
		})
		soundOn := cfg.Terminal.NotifySoundEnabled()
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, i18n.T("t_term_alert_cfg_sound")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-alert-sound"), &soundOn).Label(i18n.T("t_term_alert_cfg_sound")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.Terminal.DisableNotifySound = !soundOn })
				m.saveConfigAsync()
			}
		})
		ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_desktop_global_shortcut")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, sc := range PresetGlobalShortcuts {
				if uikit.RenderToggleChip(c, p, "gsc-"+sc.ID, sc.DisplayLabel(), cfg.GlobalShortcut == sc.Value) {
					val := sc.Value
					m.updateConfig(func(c *appcfg.Config) { c.GlobalShortcut = val })
					m.saveConfigAsync()
				}
			}
		})
	})
}

// =========================================================================
// 分区 5：存储、历史备份、迁移包、WebDAV 与在线更新
// =========================================================================

func (m *Controller) renderSettingsSectionStorage(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color, showSaveBtn bool) {
	m.ensureBackupListLoaded()
	cfg := m.cfg()
	st := m.storageStats

	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		modeText := st.Mode.Label()
		if modeText == "" && m.host != nil {
			modeText = m.host.Layout().Mode.Label()
		}
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_storage_title"), i18n.Tf("t_settings_storage_hint", i18n.Args{
			"mode":  modeText,
			"size":  formatByteSize(st.TotalDiskBytes()),
			"count": st.BackupCount,
		}))
		ui.Row(c).Gap(5).Wrap().Children(func() {
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, firstNonEmpty(st.CoreEngine, "Turso Rust (MVCC)"))
			uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, firstNonEmpty(st.AnalyticsName, "DuckDB 2.0 LTS"))
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, "Pebble v2 · "+formatByteSize(st.KVBytes))
			if st.ZvecActive {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, "Zvec Proxima + FTS5")
			} else {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, "SQLite FTS5 trigram")
			}
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_settings_storage_cache_hit", i18n.Args{"pct": fmt.Sprintf("%.0f", st.Cache.HitRatio()*100)}))
		})
		detCache := cfg.Storage.EnableDetailCache
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_storage_detail_cache")).FontSize(p.FS(11.5)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-det-cache"), &detCache).Label(i18n.T("t_settings_storage_detail_cache_a11y")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.Storage.EnableDetailCache = detCache })
				m.saveConfigAsync()
			}
		})
		enZvec := cfg.Storage.EnableZvec
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_settings_storage_enable_zvec")).FontSize(p.FS(11.5)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_settings_storage_enable_zvec_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			if ui.Switch(c.Key("set-st-zvec"), &enZvec).Label(i18n.T("t_settings_storage_enable_zvec")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.Storage.EnableZvec = enZvec })
				m.saveConfigAsync()
			}
		})
		curArchiveDays := cfg.Storage.ArchiveAfterDays
		if curArchiveDays <= 0 {
			curArchiveDays = 30
		}
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_settings_storage_archive_days")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, d := range []int{7, 30, 90, 180} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-arch-d-%d", d), i18n.Tf("t_settings_storage_days_unit", i18n.Args{"days": d}), curArchiveDays == d) {
					val := d
					m.updateConfig(func(c *appcfg.Config) { c.Storage.ArchiveAfterDays = val })
					m.saveConfigAsync()
				}
			}
		})
		curMaxBk := cfg.Storage.MaxBackups
		if curMaxBk <= 0 {
			curMaxBk = 10
		}
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_settings_storage_max_backups")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, n := range []int{3, 5, 10, 20} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-max-bk-%d", n), fmt.Sprintf("%d", n), curMaxBk == n) {
					val := n
					m.updateConfig(func(c *appcfg.Config) { c.Storage.MaxBackups = val })
					m.saveConfigAsync()
				}
			}
		})
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if uikit.RenderPillButton(c, p, "set-bk-now", uikit.IconDownload, i18n.T("t_settings_storage_backup_now"), false) {
				m.createManualBackupAsync()
			}
			if uikit.RenderPillButton(c, p, "set-compact", uikit.IconRefresh, i18n.T("t_settings_storage_compact"), false) {
				m.compactStorageAsync()
			}
			if uikit.RenderPillButton(c, p, "set-archive", uikit.IconDownload, i18n.T("t_settings_storage_archive_parquet"), false) {
				m.archiveAnalyticsAsync()
			}
			if uikit.RenderPillButton(c, p, "set-open-data", uikit.IconFolder, i18n.T("t_settings_storage_open_data_dir"), false) {
				m.openAppDataFolder()
			}
			if uikit.RenderDangerAction(c, p, "set-reset-data", uikit.IconTrash, i18n.T("t_settings_storage_reset_btn")) {
				m.requestResetAppDataAndRelaunch()
			}
		})

		// 历史数据备份包列表（SHA256 校验 + 二次确认一键还原）
		ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		ui.Column(c).Gap(7).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
				ui.Icon(c, uikit.IconArchive).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_settings_backup_list_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d", len(m.backups)))
				ui.Spacer(c)
				if uikit.RenderPillButton(c, p, "set-bk-refresh", uikit.IconRefresh, i18n.T("t_settings_backup_btn_refresh"), false) {
					m.refreshBackupListAsync()
				}
			})
			if m.backupRestoring {
				ui.Row(c).Padding(7, 10).Radius(7).Gap(6).AlignItems(ui.Center).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Children(func() {
					ui.Icon(c, uikit.IconRefresh).Size(13, 13).TextColor(p.Warning).Shrink(0)
					ui.Text(c, i18n.T("t_settings_backup_restoring")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Warning)
				})
			}
			if m.backupErr != "" {
				ui.Text(c, m.backupErr).FontSize(p.FS(11)).TextColor(p.Danger)
			}
			if m.backupsLoading && len(m.backups) == 0 {
				ui.Text(c, i18n.T("t_settings_backup_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			} else if len(m.backups) == 0 {
				ui.Text(c, i18n.T("t_settings_backup_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			} else {
				for idx, bk := range m.backups {
					bkCopy := bk
					isBusy := m.backupBusyDir == bkCopy.DirPath || m.backupRestoring
					verState, hasVer := m.backupVerify[bkCopy.DirPath]
					ui.Column(c.Key(fmt.Sprintf("set-bk-row-%d-%s", idx, bkCopy.ID))).FillWidth().Padding(8, 10).Gap(5).Radius(8).
						Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
							ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, m.formatDateTimeWithTZ(bkCopy.CreatedAt)).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).SingleLine()
									uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, formatBackupReason(bkCopy.Reason))
									if bkCopy.AppVersion != "" {
										uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, "v"+strings.TrimPrefix(bkCopy.AppVersion, "v"))
									}
									if hasVer {
										if verState.OK {
											uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_settings_backup_verified_ok"))
										} else {
											uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_settings_backup_verified_fail"))
										}
									}
								})
								meta := i18n.Tf("t_settings_backup_row_meta", i18n.Args{
									"size":  formatByteSize(bkCopy.TotalBytes),
									"files": len(bkCopy.Files),
									"id":    bkCopy.ID,
								})
								ui.Text(c, meta).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
							})
							ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
								verifyLbl := i18n.T("t_settings_backup_btn_verify")
								if m.backupBusyDir == bkCopy.DirPath && !m.backupRestoring {
									verifyLbl = i18n.T("t_settings_backup_verifying")
								}
								if uikit.RenderPillButton(c, p, fmt.Sprintf("set-bk-ver-%d", idx), uikit.IconShield, verifyLbl, false) && !isBusy {
									m.verifyBackupAsync(bkCopy.DirPath)
								}
								if uikit.RenderPillButton(c, p, fmt.Sprintf("set-bk-rst-%d", idx), uikit.IconHistory, i18n.T("t_settings_backup_btn_restore"), false) && !isBusy {
									m.requestRestoreBackup(bkCopy)
								}
							})
						})
						if hasVer && !verState.OK && verState.ErrMsg != "" {
							ui.Text(c, verState.ErrMsg).FontSize(p.FS(10.5)).TextColor(p.Danger)
						}
					})
				}
			}
		})
	})

	// 自定义配置文件纳管入口
	ui.Column(c).Gap(8).Padding(10, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_settings_custom_configs_title"), i18n.T("t_settings_custom_configs_hint"))
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_settings_custom_configs_count", i18n.Args{"count": len(cfg.CustomConfigs)}))
			ui.Spacer(c)
			if uikit.RenderPrimaryAction(c, p, "set-open-custom-cfgs", uikit.IconSliders, i18n.T("t_settings_custom_configs_btn_manage")) {
				m.openCustomConfigManager()
			}
		})
	})

	// 跨机加密配置迁移包（.agentdeck_bundle）
	m.renderSettingsSyncBundleCard(c, p, secRad, secBg)

	// WebDAV 无服务器加密云同步
	m.renderSettingsWebDAVSyncCard(c, p, secRad, secBg)

	// 应用内平滑更新与在线规则源
	m.renderSettingsUpdaterCard(c, p, secRad, secBg, showSaveBtn)
}

func (m *Controller) renderSettingsSyncBundleCard(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color) {
	sb := &m.syncBundle
	ui.Column(c).Gap(9).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_sync_bundle_card_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, "AES-256-GCM")
		})
		ui.Text(c, i18n.T("t_sync_bundle_card_hint")).FontSize(p.FS(11)).TextColor(p.TextSecondary)

		// 导出区
		ui.Column(c).Gap(6).Padding(9, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
			ui.Text(c, i18n.T("t_sync_bundle_btn_export")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(180).Children(func() {
					uikit.RenderStyledInput(c, p, "sync-exp-pass", &sb.ExportPassphrase, i18n.T("t_sync_bundle_passphrase_placeholder"), i18n.T("t_sync_bundle_passphrase_label"), true)
				})
				if uikit.RenderPrimaryAction(c, p, "sync-exp-btn", uikit.IconDownload, i18n.T("t_sync_bundle_btn_export")) && !sb.ExportBusy {
					m.exportSyncBundleAsync()
				}
			})
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, i18n.T("t_sync_bundle_include_secrets")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
				ui.Switch(c.Key("sync-exp-sec"), &sb.ExportIncludeSecrets).Label(i18n.T("t_sync_bundle_include_secrets"))
			})
			if sb.ExportLastPath != "" {
				ui.Text(c, sb.ExportLastPath+" ("+formatByteSize(sb.ExportLastSize)+")").FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Success).SingleLine()
			}
			if sb.ExportLastErr != "" {
				ui.Text(c, sb.ExportLastErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
			}
		})

		// 导入与预览区
		ui.Column(c).Gap(6).Padding(9, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
			ui.Text(c, i18n.T("t_sync_bundle_btn_pick_import")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			prevPath := sb.ImportFilePath
			uikit.RenderStyledInput(c, p, "sync-imp-path", &sb.ImportFilePath, "*"+syncbundle.BundleFileExtension, i18n.T("t_sync_bundle_import_dialog_title"), false)
			if sb.ImportFilePath != prevPath {
				m.onImportFilePathChanged()
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(180).Children(func() {
					uikit.RenderStyledInput(c, p, "sync-imp-pass", &sb.ImportPassphrase, i18n.T("t_sync_bundle_passphrase_placeholder"), i18n.T("t_sync_bundle_passphrase_label"), true)
				})
				if uikit.RenderPillButton(c, p, "sync-imp-inspect", uikit.IconSearch, i18n.T("t_sync_bundle_btn_decrypt_preview"), false) && !sb.ImportBusy {
					m.inspectSyncBundleAsync()
				}
				if sb.ImportSummary != nil {
					if uikit.RenderPrimaryAction(c, p, "sync-imp-modal", uikit.IconCheck, i18n.T("t_sync_bundle_btn_apply_confirm")) {
						m.OpenSyncBundleModal()
					}
				}
			})
			if sb.ImportErr != "" {
				ui.Text(c, sb.ImportErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
			}
		})
	})
}

func (m *Controller) renderSettingsWebDAVSyncCard(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color) {
	m.ensureWebDAVPasswordLoaded()
	sb := &m.syncBundle
	cfg := m.cfg()
	wd := cfg.WebDAVSync

	ui.Column(c).Gap(8).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconGlobe).Size(14, 14).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_sync_webdav_card_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if sb.WebDAVStatus != "" {
				bg, fg := p.DangerSoft, p.Danger
				if sb.WebDAVStatusOK {
					bg, fg = p.SuccessSoft, p.Success
				}
				uikit.RenderBadge(c, p, bg, fg, sb.WebDAVStatus)
			}
		})
		ui.Text(c, i18n.T("t_sync_webdav_card_hint")).FontSize(p.FS(11)).TextColor(p.TextSecondary)

		urlVal := wd.URL
		uikit.RenderStyledInput(c, p, "wd-url", &urlVal, "https://dav.example.com/dav/", "WebDAV URL", false)
		if urlVal != wd.URL {
			val := urlVal
			m.updateConfig(func(c *appcfg.Config) { c.WebDAVSync.URL = val })
			m.saveConfigAsync()
		}
		userVal := wd.Username
		remPath := wd.RemotePath
		prevPW := sb.WebDAVPassword
		ui.Row(c).Gap(8).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(150).Children(func() {
				uikit.RenderStyledInput(c, p, "wd-user", &userVal, "username", "WebDAV Username", false)
			})
			ui.Column(c).Grow(1).MinWidth(150).Children(func() {
				uikit.RenderStyledInput(c, p, "wd-pass", &sb.WebDAVPassword, "password / app token", "WebDAV Password", true)
			})
			ui.Column(c).Grow(1).MinWidth(160).Children(func() {
				uikit.RenderStyledInput(c, p, "wd-rpath", &remPath, "/agent_deck/sync.agentdeck_bundle", "WebDAV Remote Path", false)
			})
		})
		if userVal != wd.Username || remPath != wd.RemotePath {
			u, rp := userVal, remPath
			m.updateConfig(func(c *appcfg.Config) {
				c.WebDAVSync.Username = u
				c.WebDAVSync.RemotePath = rp
			})
			m.saveConfigAsync()
		}
		if sb.WebDAVPassword != prevPW {
			sb.WebDAVPasswordDirty = true
		}

		ui.Row(c).Gap(6).Wrap().Children(func() {
			if uikit.RenderPillButton(c, p, "wd-test", uikit.IconRefresh, i18n.T("t_sync_webdav_btn_test"), false) && !sb.WebDAVBusy {
				m.testWebDAVSyncAsync()
			}
			if uikit.RenderPrimaryAction(c, p, "wd-push", uikit.IconDownload, i18n.T("t_sync_webdav_btn_push")) && !sb.WebDAVBusy {
				m.pushWebDAVBundleAsync()
			}
			if uikit.RenderPillButton(c, p, "wd-pull", uikit.IconRefresh, i18n.T("t_sync_webdav_btn_pull"), false) && !sb.WebDAVBusy {
				m.pullWebDAVBundleAsync()
			}
		})
	})
}

func (m *Controller) renderSettingsUpdaterCard(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color, showSaveBtn bool) {
	cfg := m.cfg()
	ui.Column(c).Gap(8).Padding(11, 12).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconDownload).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_settings_updater_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, updater.DisplayVersion())
		})
		autoCheck := cfg.Updater.AutoCheck
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_settings_updater_auto_check")).FontSize(p.FS(11.5)).TextColor(p.Text).Grow(1)
			if ui.Switch(c.Key("set-upd-auto"), &autoCheck).Label(i18n.T("t_settings_updater_auto_check")).Changed() {
				m.updateConfig(func(c *appcfg.Config) { c.Updater.AutoCheck = autoCheck })
				m.saveConfigAsync()
			}
		})
		feedURL := cfg.Updater.FeedURL
		uikit.RenderStyledInput(c, p, "set-upd-feed", &feedURL, "https://.../latest.json", i18n.T("t_settings_updater_title"), false)
		if feedURL != cfg.Updater.FeedURL {
			val := feedURL
			m.updateConfig(func(c *appcfg.Config) { c.Updater.FeedURL = val })
			m.saveConfigAsync()
		}
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			checkLbl := i18n.T("t_settings_updater_check_now")
			if m.updateChecking {
				checkLbl = i18n.T("t_common_loading")
			}
			if uikit.RenderPillButton(c, p, "set-upd-check", uikit.IconRefresh, checkLbl, false) && !m.updateChecking {
				m.checkForUpdatesAsync(false)
			}
			if m.updateResult != nil && m.updateResult.HasUpdate {
				if uikit.RenderPrimaryAction(c, p, "set-upd-apply", uikit.IconDownload, i18n.T("t_settings_updater_apply_upgrade")) && !m.updateApplying {
					m.downloadAndApplyUpdateAsync()
				}
			}
			if showSaveBtn {
				ui.Spacer(c)
				if uikit.RenderPrimaryAction(c, p, "set-st-save", uikit.IconCheck, i18n.T("t_settings_save_button")) {
					m.commitWindowSizeInputs(false)
					m.pushToast(i18n.T("t_settings_saved_toast"), "", "success")
				}
			}
		})
		if m.updateApplying {
			ui.Text(c, fmt.Sprintf("%.0f%%", m.updateProgress*100)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Accent)
		}
		if m.updateErr != "" {
			ui.Text(c, m.updateErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
		}
	})
}

func (m *Controller) renderSyncBundleModal(c *ui.Context, p uikit.Palette) {
	if !m.syncBundleModalOpen {
		return
	}
	sb := &m.syncBundle
	winW, _ := c.Size()
	modalW := float32(560)
	if winW > 0 && winW-32 < modalW {
		modalW = max(340, winW-32)
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("sync-bundle-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(49).Children(func() {
			back := ui.Box(c.Key("sync-bundle-modal-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.syncBundleModalOpen = false
			}
			card := ui.Column(c.Key("sync-bundle-modal-card")).Width(modalW).MaxWidth(modalW).Padding(16).Gap(12).
				ZIndex(2).Modal().Role(ui.RoleDialog).Label(i18n.T("t_sync_bundle_card_title")).Transition(uikit.ModalMotion)
			uikit.StyleFloatingPanel(card, p, 14, false)
			card.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_sync_bundle_card_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
					if uikit.RenderIconButton(c, p, "sync-modal-close", uikit.IconClose, i18n.T("t_common_close_esc"), false) {
						m.syncBundleModalOpen = false
					}
				})
				if sb.ImportSummary != nil {
					sum := sb.ImportSummary
					ui.Row(c).Gap(6).Wrap().Children(func() {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, firstNonEmpty(sum.MachineHint, "AgentDeck"))
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, "v"+strings.TrimPrefix(sum.AppVersion, "v"))
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, m.formatDateTimeWithTZ(sum.CreatedAt))
					})
					ui.Column(c).Gap(6).Padding(10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						opts := []struct {
							key   string
							label string
							val   *bool
							count int
						}{
							{"sb-opt-cfg", "Config & Gateway", &sb.ImportOpts.ApplyConfig, sum.GatewayUpstreamCount + sum.MCPServerCount},
							{"sb-opt-prof", "Config Profiles", &sb.ImportOpts.ApplyConfigProfiles, sum.ConfigProfileCount},
							{"sb-opt-ssh", "SSH Hosts", &sb.ImportOpts.ApplySSHHosts, sum.SSHHostCount},
							{"sb-opt-price", "Model Pricing", &sb.ImportOpts.ApplyModelPricing, sum.ModelPricingCount},
							{"sb-opt-hosts", "Hosts Profiles", &sb.ImportOpts.ApplyHostsProfiles, sum.HostsProfileCount},
							{"sb-opt-sftp", "SFTP Bookmarks", &sb.ImportOpts.ApplySFTPBookmarks, sum.SFTPBookmarkCount},
							{"sb-opt-snip", "Command Snippets", &sb.ImportOpts.ApplyCommandSnippets, sum.CommandSnippetCount},
							{"sb-opt-ann", "Session Annotations", &sb.ImportOpts.ApplySessionAnnotations, sum.SessionAnnotationCount},
						}
						for _, o := range opts {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c, o.label).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
								uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("%d", o.count))
								ui.Switch(c.Key(o.key), o.val).Label(o.label)
							})
						}
					})
				} else {
					ui.Text(c, i18n.T("t_sync_err_bundle_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				}
				ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
					if uikit.RenderPillButton(c, p, "sync-modal-cancel", nil, i18n.T("t_common_cancel"), false) {
						m.syncBundleModalOpen = false
					}
					if sb.ImportPayload != nil {
						if uikit.RenderPrimaryAction(c, p, "sync-modal-apply", uikit.IconCheck, i18n.T("t_sync_bundle_btn_apply_confirm")) && !sb.ImportApplying {
							m.applySyncBundleAsync()
						}
					}
				})
			})
		})
	})
}

func (m *Controller) renderThemeSwatchChip(c *ui.Context, p uikit.Palette, meta uikit.ThemePresetMeta, active bool) bool {
	name := uikit.ThemePresetName(meta.ID)
	btn := ui.ButtonBase(c.Key("thp-"+meta.ID)).MinHeight(29).Padding(4, 9).Radius(p.ControlRadius).
		AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(i18n.Tf("t_settings_theme_swatch_a11y", i18n.Args{"name": name})).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1.5, p.Accent)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Canvas).Border(1, p.Border)
	}
	fg := p.TextSecondary
	weight := 500
	if active {
		fg = p.Accent
		weight = 700
	}
	btn.Children(func() {
		ui.Row(c).Size(22, 14).Radius(4).Background(meta.PreviewBg).Border(1, p.BorderStrong.Alpha(0.65)).
			Padding(2).Gap(2).AlignItems(ui.Center).Clip().Shrink(0).Children(func() {
			ui.Box(c).Width(7).FillHeight().Radius(2).Background(meta.PreviewCard)
			ui.Box(c).Size(8, 8).Radius(99).Background(meta.PreviewAccent)
		})
		ui.Text(c, name).FontSize(p.FS(11.5)).FontWeight(p.FW(weight)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}
