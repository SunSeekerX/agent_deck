package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	syncbundle "agent_deck/internal/modules/settings/sync_bundle"
	"github.com/egoist/mygo/style"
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
	Icon     *ui.SVG
}

var settingsSections = []settingsSectionMeta{
	{"general", "t_settings_sec_general", uikit.IconSettings},
	{"appearance", "t_settings_sec_appearance", uikit.IconPalette},
	{"editor", "t_settings_sec_editor", uikit.IconCode},
	{"terminal", "t_settings_sec_terminal", uikit.IconTerminal},
	{"gateway", "t_settings_sec_gateway", uikit.IconGateway},
	{"storage", "t_settings_sec_storage", uikit.IconDisk},
	{"logs", "t_settings_sec_logs", uikit.IconFile},
	{"heatmap", "t_settings_sec_heatmap", uikit.IconMonitor},
	{"about", "t_settings_sec_about", uikit.IconInfo},
}

func renderBoundInput(p uikit.Palette, key string, val *string, placeholder, a11yLabel string, password bool, onChange ...func(string)) *ui.TextInputElement {
	inp, _ := renderBoundInputSig(p, key, val, placeholder, a11yLabel, password, onChange...)
	return inp
}

func renderBoundInputSig(p uikit.Palette, key string, val *string, placeholder, a11yLabel string, password bool, onChange ...func(string)) (*ui.TextInputElement, *ui.Signal[string]) {
	sig := uikit.BindString(val, onChange...)
	var inp *ui.TextInputElement
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp = ui.TextInputBase(sig).Placeholder(placeholder).Password(password)
		inp.Key(key).Label(a11yLabel).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
	})
	return inp, sig
}

func renderBoundInputDynamicPassword(p uikit.Palette, key string, val *string, placeholder, a11yLabel string, passwordFn func() bool, onChange ...func(string)) (*ui.TextInputElement, *ui.Signal[string]) {
	sig := uikit.BindString(val, onChange...)
	var inp *ui.TextInputElement
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp = ui.TextInputBase(sig).Placeholder(placeholder).Password(passwordFn)
		inp.Key(key).Label(a11yLabel).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
	})
	return inp, sig
}

func (m *Controller) drawerTransition() style.Attr {
	if m.host != nil && m.host.IsRTL() {
		return uikit.DrawerMotionRTL
	}
	return uikit.DrawerMotion
}

// renderSettingsPage 渲染默认主内容区偏好设置（左侧分区导航 + 右侧宽屏分栏卡片 / 内嵌热力图 / 关于页）
func (m *Controller) renderSettingsPage(p uikit.Palette) {
	if m.winWidthInput == "" || m.winHeightInput == "" {
		m.syncWindowSizeInputs()
	}
	if m.settingsSection == "" {
		m.settingsSection = "general"
	}

	ui.Show(func() bool {
		m.settingsRev.Track()
		return !m.shutDown
	}, func() {
		ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			// 主体双栏：左侧功能分区导航（ScrollView 固定挂载在 DynamicOn 外） + 右侧宽屏配置区
			ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
				type navKey struct {
					section   string
					qEmpty    bool
					telEvents int64
					crashes   int
					edCustom  int
					hasUpdate bool
					locale    string
				}
				ui.Column().Style(style.Width(202), style.NoShrink(true), style.Height(style.Fill), style.Background(p.Rail), style.BorderColor(p.Divider), style.BorderWidth(style.Pad(0, 1, 0, 0).Logical())).Children(func() {
					ui.ScrollView().Key("set-nav-scroll").Unselectable().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() string {
							m.settingsRev.Track()
							return i18n.Active()
						}, func(_ string) {
							ui.Column().Style(style.Padding(10, 8), style.Gap(3)).Children(func() {
								for _, sec := range settingsSections {
									secCopy := sec
									label := i18n.T(secCopy.LabelKey)
									isActive := func() bool {
										m.settingsRev.Track()
										uikit.TrackQuery()
										q := ""
										if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
											q = strings.ToLower(strings.TrimSpace(m.host.Query()))
										}
										return q == "" && m.settingsSection == secCopy.ID
									}
									hovered := ui.NewSignal(false)
									btn := ui.ButtonBase().Key("set-nav-"+secCopy.ID).Style(
										style.Width(style.Fill), style.Height(33), style.Padding(0, 9), style.Radius(p.ControlRadius),
										style.Justify(style.Start), style.Align(style.Center), style.Gap(8), style.Cursor(style.CursorPointer),
										style.Background(func() style.Color {
											if isActive() {
												return p.AccentSoft
											}
											if hovered.Get() {
												return p.SurfaceSub
											}
											return style.Transparent
										}),
										uikit.ControlMotion,
									).Label(label)
									btn.OnHover(hovered.Set)
									btn.Children(func() {
										ui.Box().Style(uikit.SizeAttr(3, 14), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
											ui.Show(isActive, func() {
												ui.Box().Style(uikit.SizeAttr(2.5, 14), style.Radius(2), style.Background(p.Accent), uikit.TabIndicatorMotion("settings-nav"))
											})
										})
										ui.Icon(secCopy.Icon).Style(
											uikit.SizeAttr(14, 14), style.NoShrink(true),
											style.TextColor(func() style.Color {
												if isActive() {
													return p.Accent
												}
												return p.TextMuted
											}),
										)
										ui.Text(label).Style(
											style.FontSize(p.FS(12.5)), style.Grow(1), style.SingleLine(true),
											style.FontWeight(func() style.Weight {
												if isActive() {
													return style.Weight(p.FW(600))
												}
												return style.Weight(p.FW(500))
											}),
											style.TextColor(func() style.Color {
												if isActive() {
													return p.Accent
												}
												return p.TextSecondary
											}),
										)
										if secCopy.ID == "editor" || secCopy.ID == "heatmap" || secCopy.ID == "logs" || secCopy.ID == "about" {
											ui.DynamicOn(func() navKey {
												m.settingsRev.Track()
												m.logsRev.Track()
												m.heatmapRev.Track()
												_ = uikit.EditorFontRev().Get()
												_ = uikit.EditorMinimapRev().Get()
												_ = uikit.EditorPrefsRev().Get()
												var telTotal int64
												if m.telemetry != nil {
													telTotal = m.telemetry.TotalEvents()
												}
												edCustom := 0
												if secCopy.ID == "editor" {
													edCustom = m.cfg().EditorCustomizedCount()
												}
												return navKey{
													telEvents: telTotal,
													crashes:   len(m.logs.Crashes),
													edCustom:  edCustom,
													hasUpdate: m.appUpdate.result != nil && m.appUpdate.result.HasUpdate,
												}
											}, func(nk navKey) {
												if secCopy.ID == "editor" && nk.edCustom > 0 {
													uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", nk.edCustom))
												} else if secCopy.ID == "heatmap" && nk.telEvents > 0 {
													uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", nk.telEvents))
												} else if secCopy.ID == "logs" && nk.crashes > 0 {
													uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, fmt.Sprintf("%d", nk.crashes))
												} else if secCopy.ID == "about" {
													bg, tFg := p.SurfaceSub, p.TextMuted
													if nk.hasUpdate {
														bg, tFg = p.SuccessSoft, p.Success
													}
													uikit.RenderTinyTag(p, bg, tFg, updater.DisplayVersion())
												}
											})
										}
									})
									btn.OnClick(uikit.Action(func() {
										changedSec := m.settingsSection != secCopy.ID
										m.settingsSection = secCopy.ID
										if changedSec && m.pageScroll != nil {
											m.pageScroll.ScrollTo(0, 0)
										}
										if secCopy.ID == "about" {
											m.refreshAboutSnapshot()
										} else if secCopy.ID == "editor" {
											m.syncEditorInputsFromConfig()
										} else if secCopy.ID == "storage" {
											m.refreshStorageStatsAsync()
											m.ensureBackupListLoaded()
										} else if secCopy.ID == "logs" {
											m.refreshLogsAndCrashesAsync()
										}
										if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
											m.host.SetQuery("")
										}
										m.settingsRev.Bump()
									}))
								}
							})
						})
					})
				})

				type contentModeKey struct {
					mode   string // "heatmap" | "terminal" | "scroll"
					locale string
				}
				type sectionSlotKey struct {
					section string
					query   string
					locale  string
				}
				ui.DynamicOn(func() contentModeKey {
					m.settingsRev.Track()
					uikit.TrackQuery()
					q := ""
					if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
						q = strings.ToLower(strings.TrimSpace(m.host.Query()))
					}
					mode := "scroll"
					if q == "" && m.settingsSection == "heatmap" {
						mode = "heatmap"
					} else if q == "" && m.settingsSection == "terminal" {
						mode = "terminal"
					}
					return contentModeKey{mode: mode, locale: i18n.Active()}
				}, func(mk contentModeKey) {
					if mk.mode == "heatmap" {
						m.syncLogsWatchState(false)
						ui.Column().Key("set-mode-heatmap").Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.MinHeight(0), uikit.PageEnterMotion).Children(func() {
							m.renderHeatmapModule(p)
						})
						return
					}
					if mk.mode == "terminal" {
						m.syncLogsWatchState(false)
						secRad := max(p.CardRadius-1, 6)
						secBg := p.Card
						ui.Column().Key("set-mode-terminal").Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.MinHeight(0), style.Padding(16, 22, 24, 22), style.Align(style.Start), uikit.PageEnterMotion).Children(func() {
							ui.Column().Style(style.Width(style.Fill), style.MaxWidth(920), style.Grow(1), style.MinHeight(0), style.Align(style.Stretch), style.Gap(14)).Children(func() {
								m.renderSettingsSectionTerminal(p, secRad, secBg, true)
							})
						})
						return
					}

					// 主配置区 ScrollView 固定挂载在 DynamicOn 外；内部仅随 section/query/locale 切换，不因分区内开关/输入重建
					setPageSV := ui.ScrollView().Key("set-page-scroll").Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.MinHeight(0))
					m.pageScroll = uikit.AttachResponsiveWheelScroll(setPageSV, m.pageScroll)
					setPageSV.Children(func() {
						secRad := max(p.CardRadius-1, 6)
						secBg := p.Card
						ui.DynamicOn(func() sectionSlotKey {
							m.settingsRev.Track()
							uikit.TrackQuery()
							q := ""
							if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
								q = strings.ToLower(strings.TrimSpace(m.host.Query()))
							}
							sec := m.settingsSection
							if sec == "" {
								sec = "general"
							}
							return sectionSlotKey{section: sec, query: q, locale: i18n.Active()}
						}, func(sk sectionSlotKey) {
							ui.Column().Key("set-sec-"+sk.section+"-"+sk.query).Selectable().Style(style.Width(style.Fill), style.Padding(16, 22, 24, 22), style.Align(style.Start), uikit.PageEnterMotion).Children(func() {
								ui.Column().Style(style.Width(style.Fill), style.MaxWidth(920), style.Align(style.Stretch), style.Gap(14)).Children(func() {
									if sk.query != "" {
										matched := m.renderSettingsSearchResults(p, secRad, secBg, sk.query, false)
										if !matched {
											ui.Column().Style(style.Width(style.Fill), style.Padding(32, 16), style.Align(style.Center), style.Justify(style.Center), style.Gap(8)).Children(func() {
												ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
												ui.Text(i18n.T("t_settings_search_empty")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
											})
										}
										return
									}
									if sk.section != "logs" {
										m.syncLogsWatchState(false)
									}
									m.renderSettingsSectionByID(p, secRad, secBg, sk.section, false)
								})
							})
						})
					})
				})
			})
		})
	})
}

// renderSettingsDrawer 渲染右侧滑出偏好设置抽屉浮层
func (m *Controller) renderSettingsDrawer(p uikit.Palette) {
	c := ui.Current()
	topOffset := settingsTopBarHeight + 8
	winSize := c.Size()
	panelWidthAttr := style.Dynamic(func() style.Attr {
		winW := winSize.Get().Width
		panelW := float32(520)
		if winW > 0 && winW-24 < panelW {
			panelW = max(320, winW-24)
		}
		return style.Width(panelW)
	})

	ui.Show(func() bool {
		m.modalRev.Track()
		return !m.shutDown && m.settingsOpen
	}, func() {
		ui.Overlay(func() {
			if m.winWidthInput == "" || m.winHeightInput == "" {
				m.syncWindowSizeInputs()
			}
			if m.settingsDrawerFilter == "" {
				m.settingsDrawerFilter = "all"
			}

			mask := uikit.NewDialogMaskLock("settings_drawer", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					m.CloseDrawer()
				}),
			})
			back := ui.Box().Key("settings-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(22), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 22)

			panel := ui.Column().Key("settings-panel").Selectable().Style(style.Position(style.Absolute), style.Top(topOffset), style.InsetEnd(10), style.Bottom(uikit.DialogMaskHintReserve), panelWidthAttr, style.Overflow(style.Clip), style.ZIndex(23), m.drawerTransition()).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_settings_title"))
			mask.BindPanel(panel)
			uikit.StyleFloatingPanel(panel, p, 14, true)

				panel.Children(func() {
					ui.Row().Style(style.Height(settingsTopBarHeight), style.NoShrink(true), style.Padding(0, 14), style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(i18n.T("t_settings_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						ui.DynamicOn(func() struct {
							mask   bool
							locale string
						} {
							m.settingsRev.Track()
							m.modalRev.Track()
							return struct {
								mask   bool
								locale string
							}{m.privacyMask(), i18n.Active()}
						}, func(pk struct {
							mask   bool
							locale string
						}) {
							uikit.RenderPrivacyToggleButton(p, "set-drawer-privacy", pk.mask, true, m.togglePrivacyMask)
						})
						uikit.RenderPillButton(p, "set-drawer-to-page", uikit.IconFocus, i18n.T("t_settings_btn_open_page"), false, func() {
							m.setSettingsLayout(appcfg.SettingsLayoutPage)
						})
						uikit.RenderIconButton(p, "close-settings", uikit.IconClose, i18n.T("t_common_close_esc"), false, func() {
							m.CloseDrawer()
						})
					})

					type drawerFilterKey struct {
						filter string
						locale string
					}
					ui.DynamicOn(func() drawerFilterKey {
						m.modalRev.Track()
						return drawerFilterKey{filter: m.settingsDrawerFilter, locale: i18n.Active()}
					}, func(fk drawerFilterKey) {
						ui.Row().Style(style.Padding(8, 14), style.Gap(5), style.Wrap(true), style.Align(style.Center), style.Background(p.TopBar), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							uikit.RenderToggleChip(p, "setd-sec-all", i18n.T("t_settings_sec_all"), fk.filter == "all", func() {
								m.settingsDrawerFilter = "all"
								m.modalRev.Bump()
							})
							for _, sec := range settingsSections {
								secID := sec.ID
								uikit.RenderToggleChip(p, "setd-sec-"+secID, i18n.T(sec.LabelKey), fk.filter == secID, func() {
									m.settingsDrawerFilter = secID
									if secID == "about" {
										m.refreshAboutSnapshot()
									} else if secID == "logs" {
										m.refreshLogsAndCrashesAsync()
									}
									m.modalRev.Bump()
								})
							}
						})
					})

					ui.DynamicOn(func() struct {
						isHeatmap bool
						locale    string
					} {
						m.modalRev.Track()
						return struct {
							isHeatmap bool
							locale    string
						}{m.settingsDrawerFilter == "heatmap", i18n.Active()}
					}, func(hk struct {
						isHeatmap bool
						locale    string
					}) {
						if hk.isHeatmap {
							m.syncLogsWatchState(false)
							ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
								m.renderHeatmapModule(p)
							})
							return
						}

						// 抽屉内容区 ScrollView 固定挂载在 DynamicOn 外
						setDrawerSV := ui.ScrollView().Key("set-drawer-scroll").Style(style.Grow(1), style.MinHeight(0))
						uikit.AttachResponsiveWheelScroll(setDrawerSV, nil)
						setDrawerSV.Children(func() {
							secRad := max(p.CardRadius-2, 5)
							secBg := p.Card
							if p.UseLiquidGlass {
								secBg = p.Card.Alpha(0.74)
							} else if p.DrawerBlurRadius > 0 {
								secBg = p.Card.Alpha(0.84)
							}
							ui.DynamicOn(func() drawerFilterKey {
								m.modalRev.Track()
								return drawerFilterKey{filter: m.settingsDrawerFilter, locale: i18n.Active()}
							}, func(fk drawerFilterKey) {
								ui.Column().Selectable().Style(style.Padding(14, 16), style.Gap(14), uikit.PageEnterMotion).Children(func() {
									if fk.filter == "all" {
										m.syncLogsWatchState(false)
										m.renderSettingsSectionGeneral(p, secRad, secBg, true)
										m.renderSettingsSectionAppearance(p, secRad, secBg)
										m.renderSettingsSectionEditor(p, secRad, secBg)
										m.renderSettingsSectionTerminal(p, secRad, secBg, false)
										m.renderSettingsSectionGateway(p, secRad, secBg)
										m.renderSettingsSectionStorage(p, secRad, secBg, true)
									} else {
										if fk.filter != "logs" {
											m.syncLogsWatchState(false)
										}
										m.renderSettingsSectionByID(p, secRad, secBg, fk.filter, true)
									}
								})
							})
						})
					})
				})
		})
	})
}

func (m *Controller) renderSettingsSectionByID(p uikit.Palette, secRad float32, secBg style.Color, id string, inDrawer bool) {
	switch id {
	case "appearance":
		m.renderSettingsSectionAppearance(p, secRad, secBg)
	case "editor":
		m.renderSettingsSectionEditor(p, secRad, secBg)
	case "terminal":
		m.renderSettingsSectionTerminal(p, secRad, secBg, false)
	case "gateway":
		m.renderSettingsSectionGateway(p, secRad, secBg)
	case "storage":
		m.renderSettingsSectionStorage(p, secRad, secBg, inDrawer)
	case "logs":
		m.renderSettingsSectionLogs(p, secRad, secBg)
	case "about":
		m.renderSettingsSectionAbout(p, secRad, secBg, inDrawer)
	default:
		m.renderSettingsSectionGeneral(p, secRad, secBg, inDrawer)
	}
}

func (m *Controller) renderSettingsSearchResults(p uikit.Palette, secRad float32, secBg style.Color, q string, inDrawer bool) bool {
	sectionKeywords := []struct {
		id     string
		keys   []string
		tokens []string
	}{
		{"general", []string{
			"t_settings_sec_general", "t_settings_sec_general_desc",
			"t_settings_layout_title", "t_settings_lang_title", "t_settings_tz_title",
			"t_settings_window_title", "t_settings_role_heatmap_title",
			"t_privacy_settings_label", "t_privacy_settings_opt_on", "t_privacy_settings_opt_off",
		}, []string{"window", "locale", "language", "timezone", "privacy", "mask", "screenshot", "redact"}},
		{"appearance", []string{
			"t_settings_sec_appearance", "t_settings_sec_appearance_desc",
			"t_settings_appearance_title", "t_settings_brightness_title", "t_settings_theme_title",
			"t_settings_fileicons_title", "t_settings_scale_title", "t_settings_fontsize_title",
			"t_settings_uifont_title", "t_settings_monofont_title",
			"t_term_cfg_vibrancy", "t_term_cfg_vibrancy_restart_hint",
		}, []string{"theme", "dark", "light", "font", "scale", "vibrancy", "mica", "acrylic", "material"}},
		{"editor", []string{
			"t_settings_sec_editor", "t_settings_sec_editor_desc",
			"t_set_ed_card_typography", "t_set_ed_card_indent_rulers",
			"t_set_ed_card_visual", "t_set_ed_card_editing", "t_set_ed_card_save_diff",
			"t_set_ed_tab_size", "t_set_ed_indent_style", "t_set_ed_rulers",
			"t_set_ed_line_height", "t_set_ed_ligatures", "t_set_ed_soft_wrap",
			"t_set_ed_wrap_column", "t_set_ed_cursor_shape", "t_set_ed_sticky_scroll",
			"t_set_ed_folding", "t_set_ed_active_line", "t_set_ed_auto_close",
			"t_set_ed_autosave_mode", "t_set_ed_default_eol", "t_set_ed_diff_layout",
			"t_settings_editor_fontsize_title", "t_settings_editor_minimap_title",
			"t_codews_view_line_numbers", "t_codews_view_whitespace", "t_codews_view_indent_guides",
			"t_codews_save_format_on_save", "t_codews_save_trim_ws", "t_codews_save_final_nl",
			"t_codews_vim_mode", "t_codews_snippets_title", "t_codews_lsp_inlay_hints",
		}, []string{"editor", "tab", "tabsize", "indent", "spaces", "tabs", "ruler", "rulers", "column", "guide", "wrap", "softwrap", "lineheight", "minimap", "ligature", "ligatures", "cursor", "whitespace", "folding", "sticky", "autosave", "format", "vim", "emmet", "snippet", "lsp", "inlay", "diff", "history", "editorconfig", "eol", "crlf", "lf"}},
		{"terminal", []string{
			"t_settings_sec_terminal", "t_settings_sec_terminal_desc",
			"t_settings_scan_title", "t_settings_scan_include_wsl", "t_settings_terminal_title",
			"t_settings_terminal_appearance_title", "t_settings_terminal_appearance_hint",
			"t_terminal_theme_mode_dark", "t_terminal_theme_mode_light",
			"t_term_cfg_scrollback_title", "t_term_cfg_scrollback_desc",
			"t_term_cfg_sticky_scroll", "t_term_cfg_scrollbar_cmd_marks",
		}, []string{"terminal", "wsl", "pwsh", "wt", "theme", "dark", "light", "color", "palette", "ghostty", "cursor", "paste", "keybinding", "shortcut", "hotkey", "shift+enter", "scrollback", "buffer", "history", "sticky", "anchor", "command", "marks"}},
		{"gateway", []string{
			"t_settings_sec_gateway", "t_settings_sec_gateway_desc",
			"t_settings_gateway_title", "t_settings_snapshots_max_title", "t_settings_desktop_title",
			"t_term_cfg_quake_shortcut", "t_term_cfg_explorer_menu",
		}, []string{"gateway", "mcp", "tray", "shortcut", "awake", "quake", "explorer", "context"}},
		{"storage", []string{
			"t_settings_sec_storage", "t_settings_sec_storage_desc",
			"t_settings_storage_title", "t_settings_storage_usage_title",
			"t_settings_storage_rebuild_search", "t_settings_backup_list_title",
			"t_sync_bundle_card_title", "t_sync_webdav_card_title",
			"t_feeds_card_title", "t_settings_updater_title",
		}, []string{"webdav", "bundle", "aes", "gcm", "sync", "feed", "backup", "update", "disk", "usage", "memory", "heap", "fts", "index", "size"}},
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
			m.renderSettingsSectionByID(p, secRad, secBg, sk.id, inDrawer)
		}
	}
	return matched
}

// =========================================================================
// 分区 1：常规与布局
// =========================================================================

func (m *Controller) renderSettingsSectionGeneral(p uikit.Palette, secRad float32, secBg style.Color, inDrawer bool) {
	// 偏好设置打开方式：紧凑单行切换，不配冗长双行说明卡
	ui.Row().Style(style.Width(style.Fill), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		ui.Text(i18n.T("t_settings_layout_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
		ui.DynamicOn(func() struct {
			layout string
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				layout string
				locale string
			}{m.cfg().NormalizedSettingsLayout(), i18n.Active()}
		}, func(lk struct {
			layout string
			locale string
		}) {
			ui.Row().Style(style.Gap(5), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				uikit.RenderPillButton(p, "set-layout-"+appcfg.SettingsLayoutPage, uikit.IconFocus, i18n.T("t_settings_layout_page_title"), lk.layout == appcfg.SettingsLayoutPage, func() {
					m.setSettingsLayout(appcfg.SettingsLayoutPage)
				})
				uikit.RenderPillButton(p, "set-layout-"+appcfg.SettingsLayoutDrawer, uikit.IconSidebar, i18n.T("t_settings_layout_drawer_title"), lk.layout == appcfg.SettingsLayoutDrawer, func() {
					m.setSettingsLayout(appcfg.SettingsLayoutDrawer)
				})
			})
		})
	})

	// 隐私保护模式（截图防泄露默认开启，单行紧凑分段切换 + Ctrl+Alt+P 提示）
	ui.Row().Style(style.Width(style.Fill), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		ui.DynamicOn(func() struct {
			mask   bool
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				mask   bool
				locale string
			}{m.privacyMask(), i18n.Active()}
		}, func(pk struct {
			mask   bool
			locale string
		}) {
			ic := uikit.IconEye
			icCol := p.Warning
			if pk.mask {
				ic = uikit.IconEyeOff
				icCol = p.Accent
			}
			ui.Row().Style(style.Grow(1), style.MinWidth(180), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Icon(ic).Style(uikit.SizeAttr(14, 14), style.TextColor(icCol), style.NoShrink(true))
				ui.Text(i18n.T("t_privacy_settings_label")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, "Ctrl+Alt+P")
			})
			idx := 1
			if pk.mask {
				idx = 0
			}
			segSig := uikit.BindInt(&idx, func(next int) {
				host.SetPrivacyMask(m.host, next == 0)
			})
			uikit.RenderSegmented(p, segSig, i18n.T("t_privacy_settings_opt_on"), i18n.T("t_privacy_settings_opt_off")).Key("set-privacy-mode")
		})
	})

	// 界面语言与时区
	ui.Column().Style(style.Gap(10), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg)).Children(func() {
		ui.DynamicOn(func() struct {
			cfgLang string
			effLoc  string
			tz      string
		} {
			m.settingsRev.Track()
			c := m.cfg()
			return struct {
				cfgLang string
				effLoc  string
				tz      string
			}{c.NormalizedLanguage(), m.effectiveLocale(), c.NormalizedTimeZone()}
		}, func(lk struct {
			cfgLang string
			effLoc  string
			tz      string
		}) {
			activeInfo := i18n.InfoFor(lk.effLoc)
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
				ui.Text(i18n.T("t_settings_lang_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
				ui.Text(i18n.Tf("t_settings_lang_current_hint", i18n.Args{"lang": activeInfo.NativeName})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
			})
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				uikit.RenderToggleChip(p, "set-lang-auto", i18n.T("t_settings_lang_follow_system"), lk.cfgLang == "auto", func() {
					m.setLanguage("auto")
				})
				for _, loc := range i18n.SupportedLocales {
					tag := loc.Tag
					uikit.RenderToggleChip(p, "set-lang-"+tag, loc.NativeName, lk.cfgLang == tag, func() {
						m.setLanguage(tag)
					})
				}
			})

			ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

			uikit.RenderFieldLabel(p, i18n.T("t_settings_tz_title"), m.timeZoneBadge(time.Now()))
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, tz := range []struct {
					val      string
					labelKey string
				}{
					{"local", "t_settings_tz_local"},
					{"Asia/Shanghai", "t_settings_tz_beijing"},
					{"UTC", "t_settings_tz_utc"},
				} {
					val := tz.val
					uikit.RenderToggleChip(p, "set-tz-"+val, i18n.T(tz.labelKey), lk.tz == val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.TimeZone = val })
						m.saveConfigAsync()
					})
				}
			})
		})
	})

	// 启动窗口大小与记忆位置（宽高输入框与开关固定挂载在 DynamicOn 外）
	cfg := m.cfg()
	ui.Column().Style(style.Gap(9), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg)).Children(func() {
		ui.DynamicOn(func() struct {
			w, h   int
			maxed  bool
			locale string
		} {
			m.settingsRev.Track()
			c := m.cfg()
			return struct {
				w, h   int
				maxed  bool
				locale string
			}{c.EffectiveWindowWidth(), c.EffectiveWindowHeight(), c.StartMaximized, i18n.Active()}
		}, func(wk struct {
			w, h   int
			maxed  bool
			locale string
		}) {
			uikit.RenderFieldLabel(p, i18n.T("t_settings_window_title"), i18n.Tf("t_settings_window_preset_hint", i18n.Args{
				"w": wk.w,
				"h": wk.h,
			}))
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, wp := range startupWindowPresets {
					w, h := wp.W, wp.H
					active := !wk.maxed && wk.w == w && wk.h == h
					uikit.RenderToggleChip(p, fmt.Sprintf("winp-%dx%d", w, h), i18n.T(wp.LabelKey), active, func() {
						m.updateConfig(func(c *appcfg.Config) {
							c.WindowWidth = w
							c.WindowHeight = h
							c.StartMaximized = false
						})
						m.syncWindowSizeInputs()
						m.saveConfigAsync()
						m.settingsRev.Bump()
					})
				}
			})
		})

		var winWSig, winHSig *ui.Signal[string]
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			ui.Text(i18n.T("t_settings_window_width_short")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
			ui.Box().Style(style.Width(74)).Children(func() {
				_, winWSig = renderBoundInputSig(p, "set-win-w", &m.winWidthInput, "1280", i18n.T("t_settings_window_width_a11y"), false)
			})
			ui.Text("×").Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_settings_window_height_short")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
			ui.Box().Style(style.Width(74)).Children(func() {
				_, winHSig = renderBoundInputSig(p, "set-win-h", &m.winHeightInput, "800", i18n.T("t_settings_window_height_a11y"), false)
			})
			uikit.RenderPillButton(p, "win-apply-now", uikit.IconCheck, i18n.T("t_settings_window_apply_size"), true, func() {
				m.commitWindowSizeInputs(true)
				m.settingsRev.Bump()
			})
			uikit.RenderPillButton(p, "win-read-cur", nil, i18n.T("t_settings_window_read_current"), false, func() {
				m.captureCurrentWindowSize()
				m.settingsRev.Bump()
			})
		})

		startMax := cfg.StartMaximized
		startMaxSig := uikit.BindBool(&startMax, func(v bool) {
			m.updateConfig(func(c *appcfg.Config) { c.StartMaximized = v })
			m.saveConfigAsync()
			m.settingsRev.Bump()
		})
		uikit.RenderTonedSwitchRow(p, "set-win-max", i18n.T("t_settings_window_start_maximized"), "", i18n.T("t_settings_window_start_maximized_a11y"), startMaxSig)
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek() ^ uikit.UIRev().Peek()
		}, func(_, _ uint64) {
			if winWSig != nil && winWSig.Peek() != m.winWidthInput {
				winWSig.Set(m.winWidthInput)
			}
			if winHSig != nil && winHSig.Peek() != m.winHeightInput {
				winHSig.Set(m.winHeightInput)
			}
			curMax := m.cfg().StartMaximized
			if startMaxSig != nil && startMaxSig.Peek() != curMax {
				startMax = curMax
				startMaxSig.Set(curMax)
			}
		})

		remBounds := cfg.RememberWindowBounds
		remBoundsSig := uikit.BindBool(&remBounds, func(v bool) {
			m.updateConfig(func(c *appcfg.Config) {
				c.RememberWindowBounds = v
				if !v {
					c.LastWindowX = 0
					c.LastWindowY = 0
					c.LastWindowWidth = 0
					c.LastWindowHeight = 0
					c.HasLastWindowPos = false
					c.LastWindowMaximized = false
				}
			})
			m.saveConfigAsync()
			m.settingsRev.Bump()
		})
		uikit.RenderTonedSwitchRowDefault(p, "set-win-rem", i18n.T("t_settings_window_remember_bounds"), "", i18n.T("t_settings_window_remember_bounds_a11y"), remBoundsSig, true)
	})

	// 用户角色画像与功能热力图入口
	ui.Column().Style(style.Gap(8), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg)).Children(func() {
		ui.Text(i18n.T("t_settings_role_heatmap_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
		ui.DynamicOn(func() struct {
			role   string
			locale string
		} {
			m.settingsRev.Track()
			m.heatmapRev.Track()
			return struct {
				role   string
				locale string
			}{m.cfg().NormalizedUserRole(), i18n.Active()}
		}, func(rk struct {
			role   string
			locale string
		}) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, rd := range allUserRoles {
					id := rd.ID
					uikit.RenderToggleChip(p, "set-role-"+id, i18n.T(rd.TitleKey), rk.role == id, func() {
						m.applyUserRole(id, false)
					})
				}
			})
		})
		ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, "set-open-hm", uikit.IconMonitor, i18n.T("t_settings_open_heatmap"), false, func() {
				if inDrawer {
					m.settingsDrawerFilter = "heatmap"
					m.modalRev.Bump()
				} else {
					m.settingsSection = "heatmap"
					if m.host != nil {
						m.host.SetQuery("")
					}
					m.settingsRev.Bump()
				}
			})
			uikit.RenderPillButton(p, "set-open-role-modal", uikit.IconSparkle, i18n.T("t_heatmap_feat_role_select"), false, func() {
				m.OpenRoleOnboarding()
			})
		})
	})
}

// =========================================================================
// 分区 2：外观与字体
// =========================================================================

func (m *Controller) renderSettingsSectionAppearance(p uikit.Palette, secRad float32, secBg style.Color) {
	m.ensureSystemFontsLoaded(false)
	cfg := m.cfg()

	// 外观日夜模式 + 主题亮度
	ui.Column().Style(style.Gap(10), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Box().Style(style.Grow(1)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_settings_appearance_title"), "")
			})
			uikit.RenderNonDefaultDot(p, func() bool {
				m.settingsRev.Track()
				return m.cfg().Appearance() != appcfg.AppearanceSystem
			})
		})
		ui.DynamicOn(func() struct {
			app    appcfg.AppearanceMode
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				app    appcfg.AppearanceMode
				locale string
			}{m.cfg().Appearance(), i18n.Active()}
		}, func(ak struct {
			app    appcfg.AppearanceMode
			locale string
		}) {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				for _, mode := range []struct {
					val      appcfg.AppearanceMode
					labelKey string
				}{
					{appcfg.AppearanceSystem, "t_settings_appearance_system"},
					{appcfg.AppearanceLight, "t_settings_appearance_light"},
					{appcfg.AppearanceDark, "t_settings_appearance_dark"},
				} {
					val := string(mode.val)
					uikit.RenderToggleChip(p, "set-th-"+val, i18n.T(mode.labelKey), ak.app == mode.val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.Theme = val })
						m.saveConfigAsync()
						uikit.BumpUI()
					})
				}
			})
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		curBright := cfg.EffectiveThemeBrightness()
		brightSig := ui.NewSignal(float64(curBright))
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Grow(1)).Children(func() {
				ui.Text(i18n.T("t_settings_brightness_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				uikit.RenderNonDefaultDot(p, func() bool {
					return appcfg.ClampThemeBrightness(int(math.Round(brightSig.Get()))) != appcfg.DefaultThemeBrightness
				})
			})
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", appcfg.ClampThemeBrightness(int(math.Round(brightSig.Get()))))
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Show(func() bool {
				return appcfg.ClampThemeBrightness(int(math.Round(brightSig.Get()))) != appcfg.DefaultThemeBrightness
			}, func() {
				uikit.RenderToggleChip(p, "bright-reset", i18n.T("t_common_reset"), false, func() {
					brightSig.Set(float64(appcfg.DefaultThemeBrightness))
					m.updateConfig(func(c *appcfg.Config) { c.ThemeBrightness = appcfg.DefaultThemeBrightness })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
		})
		ui.Slider(brightSig, float64(appcfg.MinThemeBrightness), float64(appcfg.MaxThemeBrightness)).Key("set-bright-slider").
			Style(style.Width(style.Fill)).Label(i18n.T("t_settings_brightness_title")).OnChange(func() {
			next := appcfg.ClampThemeBrightness(int(math.Round(brightSig.Peek())))
			if next != m.cfg().EffectiveThemeBrightness() {
				m.updateConfig(func(c *appcfg.Config) { c.ThemeBrightness = next })
				m.saveConfigAsync()
				uikit.BumpUI()
			}
		})
		ui.DynamicOn(func() int { return appcfg.ClampThemeBrightness(int(math.Round(brightSig.Get()))) }, func(activeBright int) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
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
					val := bp.val
					uikit.RenderToggleChip(p, fmt.Sprintf("bp-%d", val), i18n.T(bp.labelKey), activeBright == val, func() {
						brightSig.Set(float64(val))
						m.updateConfig(func(c *appcfg.Config) { c.ThemeBrightness = val })
						m.saveConfigAsync()
						uikit.BumpUI()
					})
				}
			})
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Box().Style(style.Grow(1)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_term_cfg_vibrancy"), i18n.T("t_term_cfg_vibrancy_restart_hint"))
			})
			uikit.RenderNonDefaultDot(p, func() bool {
				m.settingsRev.Track()
				return m.cfg().Terminal.NormalizedWindowVibrancy() != "none"
			})
		})
		ui.DynamicOn(func() struct {
			vib    string
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				vib    string
				locale string
			}{m.cfg().Terminal.NormalizedWindowVibrancy(), i18n.Active()}
		}, func(vk struct {
			vib    string
			locale string
		}) {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				for _, vib := range []struct {
					val      string
					labelKey string
				}{
					{"none", "t_term_cfg_vibrancy_none"},
					{"mica", "t_term_cfg_vibrancy_mica"},
					{"acrylic", "t_term_cfg_vibrancy_acrylic"},
					{"tabbed", "t_term_cfg_vibrancy_tabbed"},
				} {
					val := vib.val
					uikit.RenderToggleChip(p, "set-vib-"+val, i18n.T(vib.labelKey), vk.vib == val, func() {
						m.setWindowVibrancy(val)
					})
				}
			})
		})
	})

	// 17 套主题预设
	ui.DynamicOn(func() struct {
		preset string
		locale string
	} {
		m.settingsRev.Track()
		return struct {
			preset string
			locale string
		}{m.cfg().NormalizedThemePreset(), i18n.Active()}
	}, func(tk struct {
		preset string
		locale string
	}) {
		activePreset := tk.preset
		ui.Column().Style(style.Gap(9), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_settings_theme_title"), i18n.Tf("t_settings_theme_current_hint", i18n.Args{
				"name": uikit.ThemePresetName(activePreset),
				"hint": uikit.ThemePresetHint(activePreset),
			}))
			for _, grpID := range uikit.ThemePresetGroups {
				ui.Column().Style(style.Gap(5)).Children(func() {
					ui.Text(uikit.ThemeGroupLabel(grpID)).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted))
					ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
						for _, meta := range uikit.AllThemePresets {
							if meta.GroupID != grpID {
								continue
							}
							id := meta.ID
							m.renderThemeSwatchChip(p, meta, activePreset == id, func() {
								m.updateConfig(func(c *appcfg.Config) { c.ThemePreset = id })
								m.saveConfigAsync()
								uikit.BumpUI()
							})
						}
					})
				})
			}
		})
	})

	// 文件与文件夹图标风格
	ui.DynamicOn(func() struct {
		pack   uikit.FileIconPackID
		locale string
	} {
		m.settingsRev.Track()
		return struct {
			pack   uikit.FileIconPackID
			locale string
		}{m.effectiveFileIconPack(), i18n.Active()}
	}, func(ik struct {
		pack   uikit.FileIconPackID
		locale string
	}) {
		curIconPack := ik.pack
		ui.Column().Style(style.Gap(8), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_settings_fileicons_title"), i18n.T("t_settings_fileicons_hint"))
			previewIDs := []string{"folder_src_open", "folder_config", "go", "typescript", "vue", "package_json", "docker"}
			packs := []struct {
				id       uikit.FileIconPackID
				titleKey string
				descKey  string
			}{
				{uikit.FileIconPackMaterial, "t_settings_fileicons_material_title", "t_settings_fileicons_material_desc"},
				{uikit.FileIconPackCatppuccin, "t_settings_fileicons_catppuccin_title", "t_settings_fileicons_catppuccin_desc"},
			}
			ui.Row().Style(style.Gap(8), style.Wrap(true), style.Align(style.Stretch)).Children(func() {
				for _, pk := range packs {
					pkCopy := pk
					active := curIconPack == pkCopy.id
					var stateAttr style.Attr
					if active {
						stateAttr = style.Of(style.Background(p.AccentSoft), style.BorderWidth(1.5), style.BorderColor(p.Accent))
					} else {
						stateAttr = style.Of(style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border), style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong)))
					}
					card := ui.ButtonBase().Key("set-ficon-"+string(pkCopy.id)).Style(style.Grow(1), style.MinWidth(200), style.Padding(9, 10), style.Radius(p.ControlRadius), style.Justify(style.Start), style.Align(style.Start), style.Cursor(style.CursorPointer), stateAttr).Label(i18n.T(pkCopy.titleKey))
					card.Children(func() {
						ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								fg := p.Text
								if active {
									fg = p.Accent
								}
								ui.Text(i18n.T(pkCopy.titleKey)).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))
								if active {
									uikit.RenderTinyTag(p, p.Card, p.Accent, i18n.T("t_heatmap_role_current_badge"))
								}
							})
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								for _, id := range previewIDs {
									if svg := uikit.LoadEmbeddedFileIconSVG(pkCopy.id, p.Dark, id); svg != nil {
										ui.Image(svg).Style(uikit.SizeAttr(15, 15), style.NoShrink(true))
									}
								}
							})
							ui.Text(i18n.T(pkCopy.descKey)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
						})
					})
					card.OnClick(uikit.Action(func() {
						id := string(pkCopy.id)
						m.updateConfig(func(c *appcfg.Config) { c.FileIconTheme = id })
						m.saveConfigAsync()
						m.trackFeature(telemetry.CategorySwitch, "settings.file_icon_theme", "settings", map[string]string{"pack": id})
						uikit.BumpUI()
					}))
				}
			})
		})
	})

	// 全局缩放、字号、界面字体与等宽代码字体
	ui.Column().Style(style.Gap(10), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		curScale := cfg.EffectiveUIScale()
		scaleSig := ui.NewSignal(float64(curScale))
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(i18n.T("t_settings_scale_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
			ui.Text("Ctrl +/-/0").Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", appcfg.ClampUIScale(int(math.Round(scaleSig.Get()))))
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Show(func() bool {
				return appcfg.ClampUIScale(int(math.Round(scaleSig.Get()))) != appcfg.DefaultUIScale
			}, func() {
				uikit.RenderToggleChip(p, "scale-reset", i18n.T("t_common_reset"), false, func() {
					scaleSig.Set(float64(appcfg.DefaultUIScale))
					m.updateConfig(func(c *appcfg.Config) { c.UIScale = appcfg.DefaultUIScale })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
		})
		ui.Slider(scaleSig, float64(appcfg.MinUIScale), float64(appcfg.MaxUIScale)).Key("set-scale-slider").
			Style(style.Width(style.Fill)).Label(i18n.T("t_settings_scale_a11y")).OnChange(func() {
			next := appcfg.ClampUIScale(int(math.Round(scaleSig.Peek())))
			if next != m.cfg().EffectiveUIScale() {
				m.updateConfig(func(c *appcfg.Config) { c.UIScale = next })
				m.saveConfigAsync()
				uikit.BumpUI()
			}
		})
		ui.DynamicOn(func() int { return appcfg.ClampUIScale(int(math.Round(scaleSig.Get()))) }, func(activeScale int) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, sp := range []int{85, 95, 100, 110, 125, 140} {
					val := sp
					uikit.RenderToggleChip(p, fmt.Sprintf("sc-%d", val), fmt.Sprintf("%d%%", val), activeScale == val, func() {
						scaleSig.Set(float64(val))
						m.updateConfig(func(c *appcfg.Config) { c.UIScale = val })
						m.saveConfigAsync()
						uikit.BumpUI()
					})
				}
			})
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		curFS := cfg.EffectiveFontSize()
		fsSig := ui.NewSignal(float64(curFS))
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(i18n.T("t_settings_fontsize_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d px", appcfg.ClampFontSize(int(math.Round(fsSig.Get()))))
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Show(func() bool {
				return appcfg.ClampFontSize(int(math.Round(fsSig.Get()))) != appcfg.DefaultFontSize
			}, func() {
				uikit.RenderToggleChip(p, "fs-reset", i18n.T("t_common_reset"), false, func() {
					fsSig.Set(float64(appcfg.DefaultFontSize))
					m.updateConfig(func(c *appcfg.Config) { c.FontSize = appcfg.DefaultFontSize })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
		})
		ui.Slider(fsSig, float64(appcfg.MinFontSize), float64(appcfg.MaxFontSize)).Key("set-fs-slider").
			Style(style.Width(style.Fill)).Label(i18n.T("t_settings_fontsize_title")).OnChange(func() {
			next := appcfg.ClampFontSize(int(math.Round(fsSig.Peek())))
			if next != m.cfg().EffectiveFontSize() {
				m.updateConfig(func(c *appcfg.Config) { c.FontSize = next })
				m.saveConfigAsync()
				uikit.BumpUI()
			}
		})
		ui.DynamicOn(func() int { return appcfg.ClampFontSize(int(math.Round(fsSig.Get()))) }, func(activeFS int) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, sz := range []int{12, 13, 14, 15, 16, 18} {
					val := sz
					uikit.RenderToggleChip(p, fmt.Sprintf("fs-%d", val), fmt.Sprintf("%dpx", val), activeFS == val, func() {
						fsSig.Set(float64(val))
						m.updateConfig(func(c *appcfg.Config) { c.FontSize = val })
						m.saveConfigAsync()
						uikit.BumpUI()
					})
				}
			})
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		curEdFS := cfg.EffectiveEditorFontSize()
		edFSSig := ui.NewSignal(float64(curEdFS))
		ui.Watch(uikit.EditorFontRev().Get, func(_, _ uint64) {
			cur := float64(uikit.EditorFontSize())
			if edFSSig.Peek() != cur {
				edFSSig.Set(cur)
			}
		})
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(i18n.T("t_settings_editor_fontsize_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
			ui.Text("Ctrl +/-/0").Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d px", appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Get()))))
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Show(func() bool {
				return appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Get()))) != appcfg.DefaultEditorFontSize
			}, func() {
				uikit.RenderToggleChip(p, "edfs-reset", i18n.T("t_common_reset"), false, func() {
					edFSSig.Set(float64(appcfg.DefaultEditorFontSize))
					uikit.SetEditorFontSize(appcfg.DefaultEditorFontSize)
					m.updateConfig(func(c *appcfg.Config) { c.EditorFontSize = appcfg.DefaultEditorFontSize })
					m.saveConfigAsync()
				})
			})
		})
		ui.Slider(edFSSig, float64(appcfg.MinEditorFontSize), float64(appcfg.MaxEditorFontSize)).Key("set-edfs-slider").
			Style(style.Width(style.Fill)).Label(i18n.T("t_settings_editor_fontsize_title")).OnChange(func() {
			next := appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Peek())))
			if next != m.cfg().EffectiveEditorFontSize() {
				uikit.SetEditorFontSize(next)
				m.updateConfig(func(c *appcfg.Config) { c.EditorFontSize = next })
				m.saveConfigAsync()
			}
		})
		ui.DynamicOn(func() int { return appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Get()))) }, func(activeEdFS int) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, sz := range []int{11, 12, 13, 14, 16, 18, 20} {
					val := sz
					uikit.RenderToggleChip(p, fmt.Sprintf("edfs-%d", val), fmt.Sprintf("%dpx", val), activeEdFS == val, func() {
						edFSSig.Set(float64(val))
						uikit.SetEditorFontSize(val)
						m.updateConfig(func(c *appcfg.Config) { c.EditorFontSize = val })
						m.saveConfigAsync()
					})
				}
			})
		})

		edMinimap := cfg.EditorMinimapEnabled()
		edMMSig := uikit.BindBool(&edMinimap, func(v bool) {
			uikit.SetEditorMinimapVisible(v)
			m.updateConfig(func(c *appcfg.Config) { c.SetEditorMinimapEnabled(v) })
			m.saveConfigAsync()
		})
		ui.Watch(uikit.EditorMinimapRev().Get, func(_, _ uint64) {
			cur := uikit.EditorMinimapVisible()
			if edMMSig.Peek() != cur {
				edMinimap = cur
				edMMSig.Set(cur)
			}
		})
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text(i18n.T("t_settings_editor_minimap_title")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
			uikit.RenderPillButton(p, "set-app-goto-editor", uikit.IconCode, i18n.T("t_set_ed_more_btn"), false, func() {
				m.JumpSection("editor")
			})
			ui.Switch(edMMSig, "").Key("set-ed-minimap").Label(i18n.T("t_settings_editor_minimap_title"))
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		uikit.RenderFieldLabel(p, i18n.T("t_settings_uifont_title"), "")
		ui.DynamicOn(func() struct {
			fs       appcfg.FontStyle
			noCustom bool
			locale   string
		} {
			m.settingsRev.Track()
			c := m.cfg()
			return struct {
				fs       appcfg.FontStyle
				noCustom bool
				locale   string
			}{c.NormalizedFontStyle(), strings.TrimSpace(c.CustomFontFamily) == "", i18n.Active()}
		}, func(fk struct {
			fs       appcfg.FontStyle
			noCustom bool
			locale   string
		}) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, fs := range uikit.AllFontStyles {
					val := string(fs)
					uikit.RenderToggleChip(p, "set-font-"+val, uikit.FontStyleLabel(fs), fk.fs == fs && fk.noCustom, func() {
						m.updateConfig(func(c *appcfg.Config) {
							c.FontStyle = val
							c.CustomFontFamily = ""
						})
						m.saveConfigAsync()
						uikit.BumpUI()
					})
				}
			})
		})

		customFont := cfg.CustomFontFamily
		var customFontSig *ui.Signal[string]
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(180)).Children(func() {
				_, customFontSig = renderBoundInputSig(p, "set-custom-font", &customFont, i18n.T("t_settings_uifont_custom_placeholder"), i18n.T("t_settings_uifont_custom_a11y"), false, func(val string) {
					m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = val })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
			ui.DynamicOn(func() struct {
				open   bool
				count  int
				locale string
			} {
				m.settingsRev.Track()
				return struct {
					open   bool
					count  int
					locale string
				}{m.settingsUIFontPickerOpen, len(m.systemFonts), i18n.Active()}
			}, func(pk struct {
				open   bool
				count  int
				locale string
			}) {
				uiPickLbl := i18n.Tf("t_settings_font_picker_btn", i18n.Args{"count": pk.count})
				if pk.open {
					uiPickLbl = i18n.T("t_settings_font_picker_collapse")
				}
				uikit.RenderPillButton(p, "toggle-uifont-picker", uikit.IconChevronDown, uiPickLbl, pk.open, func() {
					m.settingsUIFontPickerOpen = !m.settingsUIFontPickerOpen
					if m.settingsUIFontPickerOpen {
						m.ensureSystemFontsLoaded(false)
					}
					m.settingsRev.Bump()
				})
			})

			uikit.RenderPillButton(p, "open-uifont-modal", uikit.IconFocus, i18n.T("t_settings_uifont_title"), false, func() {
				m.OpenUIFontPickerModal()
			})

			ui.Show(func() bool { return customFontSig != nil && strings.TrimSpace(customFontSig.Get()) != "" }, func() {
				uikit.RenderPillButton(p, "clr-custom-font", nil, i18n.T("t_common_clear"), false, func() {
					customFontSig.Set("")
					m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = "" })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek() ^ uikit.UIRev().Peek()
		}, func(_, _ uint64) {
			cur := m.cfg().CustomFontFamily
			if customFontSig != nil && customFontSig.Peek() != cur {
				customFont = cur
				customFontSig.Set(cur)
			}
		})
		ui.Show(func() bool {
			m.settingsRev.Track()
			return m.settingsUIFontPickerOpen
		}, func() {
			m.renderSystemFontPickerBody(
				p, "uifont",
				func() string { return termkit.PrimaryFontName(m.cfg().CustomFontFamily) },
				&m.settingsUIFontSearch,
				&m.settingsUIFontOnlyMono,
				false,
				func(family string) {
					m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = family })
					m.saveConfigAsync()
					uikit.BumpUI()
				},
			)
		})
		m.renderFontWeightSelector(
			p, "ui-fw",
			i18n.T("t_settings_uifont_weight_title"),
			cfg.EffectiveFontWeight(),
			func(w int) {
				m.updateConfig(func(c *appcfg.Config) { c.FontWeight = w })
				m.saveConfigAsync()
				uikit.BumpUI()
			},
		)

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		uikit.RenderFieldLabel(p, i18n.T("t_settings_monofont_title"), i18n.T("t_settings_monofont_hint"))
		ui.DynamicOn(func() struct {
			mono   string
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				mono   string
				locale string
			}{strings.TrimSpace(m.cfg().MonoFontFamily), i18n.Active()}
		}, func(mk struct {
			mono   string
			locale string
		}) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, mp := range uikit.UIMonoFontPresets {
					fam := mp.Family
					uikit.RenderToggleChip(p, "mono-"+mp.ID, mp.DisplayLabel(), strings.EqualFold(mk.mono, fam), func() {
						m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = fam })
						m.saveConfigAsync()
						uikit.BumpUI()
					})
				}
			})
		})
		monoFont := cfg.MonoFontFamily
		var monoFontSig *ui.Signal[string]
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(180)).Children(func() {
				_, monoFontSig = renderBoundInputSig(p, "set-mono-font", &monoFont, i18n.T("t_settings_monofont_custom_placeholder"), i18n.T("t_settings_monofont_custom_a11y"), false, func(val string) {
					m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = val })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
			ui.DynamicOn(func() struct {
				open   bool
				count  int
				locale string
			} {
				m.settingsRev.Track()
				return struct {
					open   bool
					count  int
					locale string
				}{m.settingsMonoFontPickerOpen, len(m.systemFonts), i18n.Active()}
			}, func(pk struct {
				open   bool
				count  int
				locale string
			}) {
				monoPickLbl := i18n.Tf("t_settings_font_picker_btn", i18n.Args{"count": pk.count})
				if pk.open {
					monoPickLbl = i18n.T("t_settings_font_picker_collapse")
				}
				uikit.RenderPillButton(p, "toggle-monofont-picker", uikit.IconChevronDown, monoPickLbl, pk.open, func() {
					m.settingsMonoFontPickerOpen = !m.settingsMonoFontPickerOpen
					if m.settingsMonoFontPickerOpen {
						m.ensureSystemFontsLoaded(false)
					}
					m.settingsRev.Bump()
				})
			})

			uikit.RenderPillButton(p, "open-monofont-modal", uikit.IconFocus, i18n.T("t_settings_monofont_title"), false, func() {
				m.OpenMonoFontPickerModal()
			})

			ui.Show(func() bool { return monoFontSig != nil && strings.TrimSpace(monoFontSig.Get()) != "" }, func() {
				uikit.RenderPillButton(p, "clr-mono-font", nil, i18n.T("t_common_clear"), false, func() {
					monoFontSig.Set("")
					m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = "" })
					m.saveConfigAsync()
					uikit.BumpUI()
				})
			})
			uikit.RenderPillButton(p, "sync-mono-term", nil, i18n.T("t_settings_monofont_sync_terminal"), false, func() {
				curCfg := m.cfg()
				targetTermFont := strings.TrimSpace(curCfg.MonoFontFamily)
				if targetTermFont == "" {
					targetTermFont = termkit.PrimaryFontName(uikit.EffectiveMonoFontFamily(""))
				}
				fw := curCfg.EffectiveMonoFontWeight()
				m.updateConfig(func(c *appcfg.Config) {
					c.Terminal.FontFamily = targetTermFont
					c.Terminal.FontWeight = fw
				})
				m.saveConfigAsync()
				m.pushToast(i18n.T("t_settings_monofont_sync_toast_title"), fmt.Sprintf("%s (%d)", targetTermFont, fw), "success")
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek() ^ uikit.UIRev().Peek()
		}, func(_, _ uint64) {
			cur := m.cfg().MonoFontFamily
			if monoFontSig != nil && monoFontSig.Peek() != cur {
				monoFont = cur
				monoFontSig.Set(cur)
			}
		})
		ui.Show(func() bool {
			m.settingsRev.Track()
			return m.settingsMonoFontPickerOpen
		}, func() {
			m.renderSystemFontPickerBody(
				p, "monofont",
				func() string { return termkit.PrimaryFontName(m.cfg().MonoFontFamily) },
				&m.settingsMonoFontSearch,
				&m.settingsMonoFontOnlyMono,
				true,
				func(family string) {
					m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = family })
					m.saveConfigAsync()
					uikit.BumpUI()
				},
			)
		})
		m.renderFontWeightSelector(
			p, "mono-fw",
			i18n.T("t_settings_monofont_weight_title"),
			cfg.EffectiveMonoFontWeight(),
			func(w int) {
				m.updateConfig(func(c *appcfg.Config) { c.MonoFontWeight = w })
				m.saveConfigAsync()
				uikit.BumpUI()
			},
		)
	})
}

func (m *Controller) renderFontWeightSelector(p uikit.Palette, keyPrefix, title string, curWeight int, onChange func(w int)) {
	initWeight := float64(curWeight)
	if initWeight < 200 {
		initWeight = 200
	}
	if initWeight > 700 {
		initWeight = 700
	}
	fwSig := ui.NewSignal(initWeight)
	snapWeight := func(v float64) int {
		return appcfg.ClampFontWeight(int(math.Round(v/50.0)) * 50)
	}
	lastApplied := curWeight
	ui.Column().Key(keyPrefix + "-wrap").Style(style.Gap(6)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(title).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Grow(1))
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d", snapWeight(fwSig.Get()))
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Show(func() bool { return snapWeight(fwSig.Get()) != appcfg.DefaultFontWeight }, func() {
				uikit.RenderToggleChip(p, keyPrefix+"-reset", i18n.T("t_common_reset"), false, func() {
					fwSig.Set(float64(appcfg.DefaultFontWeight))
					lastApplied = appcfg.DefaultFontWeight
					onChange(appcfg.DefaultFontWeight)
				})
			})
		})
		ui.Slider(fwSig, 200, 700).Key(keyPrefix + "-slider").
			Style(style.Width(style.Fill)).Label(title).OnChange(func() {
			next := snapWeight(fwSig.Peek())
			if next != lastApplied {
				lastApplied = next
				onChange(next)
			}
		})
		ui.DynamicOn(func() int { return snapWeight(fwSig.Get()) }, func(activeWeight int) {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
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
					val := w.val
					uikit.RenderToggleChip(p, fmt.Sprintf("%s-%d", keyPrefix, val), i18n.T(w.labelKey), activeWeight == val, func() {
						fwSig.Set(float64(val))
						lastApplied = val
						onChange(val)
					})
				}
			})
		})
	})
}

func (m *Controller) renderSystemFontPickerBody(
	p uikit.Palette,
	idPrefix string,
	activePrimaryFn func() string,
	search *string,
	onlyMono *bool,
	isCodeFont bool,
	onPick func(family string),
) {
	m.ensureSystemFontsLoaded(false)
	searchRev := ui.NewSignal(0)
	searchSig := uikit.BindString(search, func(string) {
		searchRev.Set(searchRev.Peek() + 1)
	})

	ui.Column().Key("set-fp-"+idPrefix).Style(style.Width(style.Fill), style.Padding(10), style.Gap(8), style.Radius(10), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.BorderStrong)).Children(func() {
		ui.DynamicOn(func() struct {
			onlyMono bool
			count    int
			locale   string
		} {
			m.settingsRev.Track()
			m.modalRev.Track()
			return struct {
				onlyMono bool
				count    int
				locale   string
			}{*onlyMono, len(m.systemFonts), i18n.Active()}
		}, func(_ struct {
			onlyMono bool
			count    int
			locale   string
		}) {
			allFonts := m.systemFonts
			monoCount := 0
			for _, f := range allFonts {
				if f.Monospace {
					monoCount++
				}
			}
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				if isCodeFont {
					uikit.RenderToggleChip(p, idPrefix+"-flt-mono", i18n.Tf("t_terminal_font_filter_mono", i18n.Args{"count": monoCount}), *onlyMono, func() {
						*onlyMono = true
						searchRev.Set(searchRev.Peek() + 1)
						m.settingsRev.Bump()
						m.modalRev.Bump()
					})
					uikit.RenderToggleChip(p, idPrefix+"-flt-all", i18n.Tf("t_terminal_font_filter_all", i18n.Args{"count": len(allFonts)}), !*onlyMono, func() {
						*onlyMono = false
						searchRev.Set(searchRev.Peek() + 1)
						m.settingsRev.Bump()
						m.modalRev.Bump()
					})
				} else {
					uikit.RenderToggleChip(p, idPrefix+"-flt-all", i18n.Tf("t_terminal_font_filter_all", i18n.Args{"count": len(allFonts)}), !*onlyMono, func() {
						*onlyMono = false
						searchRev.Set(searchRev.Peek() + 1)
						m.settingsRev.Bump()
						m.modalRev.Bump()
					})
					uikit.RenderToggleChip(p, idPrefix+"-flt-mono", i18n.Tf("t_terminal_font_filter_mono", i18n.Args{"count": monoCount}), *onlyMono, func() {
						*onlyMono = true
						searchRev.Set(searchRev.Peek() + 1)
						m.settingsRev.Bump()
						m.modalRev.Bump()
					})
				}
				ui.Spacer()
				uikit.RenderPillButton(p, idPrefix+"-rescan", uikit.IconRefresh, i18n.T("t_settings_font_picker_rescan"), false, func() {
					m.ensureSystemFontsLoaded(true)
					m.settingsRev.Bump()
					m.modalRev.Bump()
				})
			})
		})

		ui.Row().Style(style.Width(style.Fill), style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
			ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))

			ui.TextInputBase(searchSig).
				Placeholder(i18n.T("t_settings_font_picker_search_placeholder")).Key(idPrefix+"-search").
				Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
				Label(i18n.T("t_terminal_font_search_label"))

			ui.Show(func() bool { return searchSig.Get() != "" }, func() {
				clr := ui.ButtonBase().Key(idPrefix+"-search-clr").Style(uikit.SizeAttr(16, 16), style.Radius(99), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer)).Label(i18n.T("t_common_clear"))
				clr.Children(func() {
					ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), style.TextColor(p.TextMuted))
				})
				clr.OnClick(func() {
					*search = ""
					searchSig.Set("")
					searchRev.Set(searchRev.Peek() + 1)
				})
			})
		})

		type fontListKey struct {
			sRev    int
			count   int
			loading bool
			mono    bool
			active  string
			locale  string
		}
		ui.DynamicOn(func() fontListKey {
			m.settingsRev.Track()
			m.modalRev.Track()
			return fontListKey{
				sRev:    searchRev.Get(),
				count:   len(m.systemFonts),
				loading: m.fontsLoading,
				mono:    *onlyMono,
				active:  activePrimaryFn(),
				locale:  m.effectiveLocale(),
			}
		}, func(lk fontListKey) {
			allFonts := m.systemFonts
			activePrimary := lk.active
			uiStyle := m.cfg().NormalizedFontStyle()
			previewSample := i18n.T("t_settings_uifont_preview_sample")
			if isCodeFont {
				previewSample = i18n.T("t_terminal_font_preview_sample")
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

			if m.fontsLoading && len(filtered) == 0 {
				ui.Box().Style(style.Width(style.Fill), style.Height(72), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_loading")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				})
				return
			}

			if len(filtered) == 0 {
				ui.Box().Style(style.Width(style.Fill), style.Height(72), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_no_match")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				})
				return
			}

			ui.Box().Style(style.Width(style.Fill), style.Height(236), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
				ui.List(filtered, func(f termkit.SystemFont) string { return f.Family }, func(f termkit.SystemFont, _ ui.ListRow) {
					selected := activePrimary != "" && (strings.EqualFold(activePrimary, f.Family) || (f.DisplayName != "" && strings.EqualFold(activePrimary, f.DisplayName)))
					var rowState style.Attr
					if selected {
						rowState = style.Of(style.Background(p.CardSelected), style.BorderWidth(1), style.BorderColor(p.AccentBorder))
					} else {
						rowState = style.Of(style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)))
					}
					row := ui.ButtonBase().Key(idPrefix+"-it-"+f.Family).Style(style.Width(style.Fill), style.Padding(7, 10), style.Radius(7), style.Justify(style.Start), style.Align(style.Center), style.Gap(8), style.Cursor(style.CursorPointer), rowState).Label(f.Label())
					previewStack := uikit.EffectiveUIFontFamilyForLocale(uiStyle, f.Family, lk.locale)
					if isCodeFont {
						previewStack = uikit.EffectiveMonoFontFamily(f.Family)
					}
					row.Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Text(f.Label()).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
								if f.Monospace {
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_terminal_font_badge_mono"))
								}
								if selected {
									ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Accent), style.NoShrink(true))
								}
							})
							previewWeight := p.FW(400)
							if isCodeFont {
								previewWeight = p.MonoWeight()
							}
							txt := ui.Text(previewSample).Style(style.Font(previewStack), style.FontWeight(style.Weight(previewWeight)), style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
							if isCodeFont {
								txt.Direction(ui.LeftToRight)
							}
						})
					})
					row.OnClick(uikit.Action(func() {
						onPick(f.Family)
					}))
				}).Key(idPrefix+"-list").
					Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(6), style.Gap(4))
			})
		})
	})
}

func (m *Controller) renderUIFontPickerModal(p uikit.Palette) {
	m.renderFontPickerModalShell(p, "ui-font-modal", i18n.T("t_settings_uifont_title"), func() bool {
		return m.settingsUIFontModalOpen
	}, func() {
		m.settingsUIFontModalOpen = false
		m.modalRev.Bump()
	}, func() {
		m.renderSystemFontPickerBody(
			p, "uifont-modal",
			func() string { return termkit.PrimaryFontName(m.cfg().CustomFontFamily) },
			&m.settingsUIFontSearch,
			&m.settingsUIFontOnlyMono,
			false,
			func(family string) {
				m.updateConfig(func(c *appcfg.Config) { c.CustomFontFamily = family })
				m.saveConfigAsync()
				m.settingsUIFontModalOpen = false
				m.modalRev.Bump()
				uikit.BumpUI()
			},
		)
	})
}

func (m *Controller) renderMonoFontPickerModal(p uikit.Palette) {
	m.renderFontPickerModalShell(p, "mono-font-modal", i18n.T("t_settings_monofont_title"), func() bool {
		return m.settingsMonoFontModalOpen
	}, func() {
		m.settingsMonoFontModalOpen = false
		m.modalRev.Bump()
	}, func() {
		m.renderSystemFontPickerBody(
			p, "monofont-modal",
			func() string { return termkit.PrimaryFontName(m.cfg().MonoFontFamily) },
			&m.settingsMonoFontSearch,
			&m.settingsMonoFontOnlyMono,
			true,
			func(family string) {
				m.updateConfig(func(c *appcfg.Config) { c.MonoFontFamily = family })
				m.saveConfigAsync()
				m.settingsMonoFontModalOpen = false
				m.modalRev.Bump()
				uikit.BumpUI()
			},
		)
	})
}

func (m *Controller) renderFontPickerModalShell(p uikit.Palette, key, title string, isOpenFn func() bool, onClose func(), body func()) {
	c := ui.Current()
	winSize := c.Size()
	modalWidthAttr := style.Dynamic(func() style.Attr {
		winW := winSize.Get().Width
		modalW := float32(560)
		if winW > 0 && winW-32 < modalW {
			modalW = max(340, winW-32)
		}
		return style.Of(style.Width(modalW), style.MaxWidth(modalW))
	})
	ui.Show(func() bool {
		m.modalRev.Track()
		return !m.shutDown && isOpenFn()
	}, func() {
		ui.Overlay(func() {
			back := ui.Box().Key(key+"-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(48), uikit.BackdropMotion)
			back.OnClick(uikit.Action(onClose))
			ui.Column().Key(key+"-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(49), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key(key+"-card").Selectable().Style(modalWidthAttr, style.Padding(16), style.Gap(12)).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(card, p, 14, false)
				card.Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Icon(uikit.IconPalette).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, key+"-close", uikit.IconClose, i18n.T("t_common_close_esc"), false, func() {
							onClose()
						})
					})
					body()
					ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
						uikit.RenderPillButton(p, key+"-done", uikit.IconCheck, i18n.T("t_common_close"), false, func() {
							onClose()
						})
					})
				})
			})
		})
	})
}

// =========================================================================
// 分区 3：终端与环境
// =========================================================================

func (m *Controller) renderSettingsSectionTerminal(p uikit.Palette, secRad float32, secBg style.Color, fullHeight bool) {
	cfg := m.cfg()

	ui.Column().Style(style.Gap(8), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_settings_scan_title"), "")
		incWSL := cfg.IncludeWSL
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Text(i18n.T("t_settings_scan_include_wsl")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
			incWSLSig := uikit.BindBool(&incWSL, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.IncludeWSL = v })
				m.saveConfigAsync()
				if m.host != nil {
					m.host.RefreshAll()
				}
				uikit.BumpUI()
			})
			ui.Switch(incWSLSig, "").Key("set-wsl").Label(i18n.T("t_settings_scan_include_wsl_a11y"))
		})
		ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
			ui.Text(i18n.T("t_settings_scan_terminal_mode")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
			ui.DynamicOn(func() struct {
				prof     string
				embedded bool
				locale   string
			} {
				m.settingsRev.Track()
				c := m.cfg()
				return struct {
					prof     string
					embedded bool
					locale   string
				}{c.TerminalProfile, c.PreferEmbeddedTerminal(), i18n.Active()}
			}, func(tk struct {
				prof     string
				embedded bool
				locale   string
			}) {
				ui.Row().Style(style.Gap(4)).Children(func() {
					for _, tp := range []struct {
						val      string
						labelKey string
					}{
						{"embedded", "t_settings_scan_term_embedded"},
						{"wt", "t_settings_scan_term_wt"},
						{"pwsh", "t_settings_scan_term_pwsh"},
					} {
						val := tp.val
						active := tk.prof == val || (val == "embedded" && tk.embedded)
						uikit.RenderToggleChip(p, "tp-"+val, i18n.T(tp.labelKey), active, func() {
							m.updateConfig(func(c *appcfg.Config) { c.TerminalProfile = val })
							m.saveConfigAsync()
						})
					}
				})
			})
		})
	})

	// 终端回滚缓冲区上限（单终端内存配额，默认 128 MB，支持快捷预设与 4..512 MB 自定义）
	ui.Column().Key("set-term-scrollback-card").Style(style.Gap(7), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_scrollback_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					return i18n.Tf("t_term_cfg_scrollback_effective", i18n.Args{"mb": m.cfg().Terminal.EffectiveScrollbackMB()})
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Spacer()
			ui.Text(i18n.T("t_term_cfg_scrollback_restart_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
		})
		ui.Text(i18n.T("t_term_cfg_scrollback_desc")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
		var sbSig *ui.Signal[string]
		ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
			ui.DynamicOn(func() struct {
				rawSB  int
				locale string
			} {
				m.settingsRev.Track()
				return struct {
					rawSB  int
					locale string
				}{m.cfg().Terminal.ScrollbackMB, i18n.Active()}
			}, func(sk struct {
				rawSB  int
				locale string
			}) {
				uikit.RenderToggleChip(p, "set-term-sb-auto", i18n.T("t_term_cfg_scrollback_auto"), sk.rawSB == 0, func() {
					m.setTerminalScrollbackMB(0)
					m.settingsRev.Bump()
				})
				for _, mb := range []int{32, 64, 128, 256, 512} {
					val := mb
					uikit.RenderToggleChip(p, fmt.Sprintf("set-term-sb-%d", val), fmt.Sprintf("%d MB", val), sk.rawSB == val, func() {
						m.setTerminalScrollbackMB(val)
						m.settingsRev.Bump()
					})
				}
			})
			ui.Box().Style(style.Width(136)).Children(func() {
				var inp *ui.TextInputElement
				inp, sbSig = renderBoundInputSig(p, "set-term-sb-custom", &m.scrollbackMBInput, i18n.T("t_term_cfg_scrollback_custom_ph"), i18n.T("t_term_cfg_scrollback_title"), false)
				inp.OnSubmit(uikit.Action(func() {
					m.commitTerminalScrollbackInput()
					m.settingsRev.Bump()
				}))
			})
			uikit.RenderPillButton(p, "set-term-sb-apply", uikit.IconCheck, i18n.T("t_term_cfg_scrollback_apply"), false, func() {
				m.commitTerminalScrollbackInput()
				m.settingsRev.Bump()
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek() ^ uikit.UIRev().Peek()
		}, func(_, _ uint64) {
			if sbSig != nil && sbSig.Peek() != m.scrollbackMBInput {
				sbSig.Set(m.scrollbackMBInput)
			}
		})
	})

	// 终端外观、配色（支持始终暗色/始终浅色/跟随界面/日夜双配色 + 600+ Ghostty/自定义配色）、字体排版与交互
	appCardAttrs := []style.Attr{
		style.Radius(secRad),
		style.Background(secBg),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
		style.Overflow(style.Clip),
	}
	if fullHeight {
		appCardAttrs = append(appCardAttrs, style.Grow(1), style.MinHeight(0))
	}
	appCard := ui.Column().Style(appCardAttrs...)
	appCard.Children(func() {
		ui.Row().Style(style.Padding(10, 12), style.Gap(8), style.Align(style.Center), style.Wrap(true), style.NoShrink(true), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(2)).Children(func() {
				ui.Text(i18n.T("t_settings_terminal_appearance_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
				ui.Text(i18n.T("t_settings_terminal_appearance_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
			})
			uikit.RenderPillButton(p, "set-open-term-ws", uikit.IconTerminal, i18n.T("t_settings_terminal_open_center_short"), false, func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleTerminal, nil)
				}
			})
		})

		if termApp, ok := host.UseService[host.TerminalAppearancePort](m.host); ok && termApp != nil {
			if fullHeight {
				termApp.RenderAppearanceFullHeight(p)
			} else {
				termApp.RenderAppearanceInline(p)
			}
		} else {
			ui.Column().Style(style.Gap(8), style.Padding(10, 12)).Children(func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					c := m.cfg()
					return i18n.Tf("t_settings_terminal_summary", i18n.Args{
						"theme":  firstNonEmpty(c.Terminal.ThemePreset, "auto"),
						"font":   firstNonEmpty(c.Terminal.FontFamily, "Cascadia Code"),
						"size":   fmt.Sprintf("%.1f", c.Terminal.FontSize),
						"weight": c.Terminal.FontWeight,
						"lh":     fmt.Sprintf("%.2f", c.Terminal.LineHeight),
					})
				}).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
				uikit.RenderPillButton(p, "set-term-fonts-modal", uikit.IconCode, i18n.T("t_settings_terminal_pick_fonts"), false, func() {
					m.OpenMonoFontPickerModal()
				})
			})
		}
	})
}

// =========================================================================
// 分区 4：网关与桌面
// =========================================================================

func (m *Controller) renderSettingsSectionGateway(p uikit.Palette, secRad float32, secBg style.Color) {
	cfg := m.cfg()

	ui.Column().Style(style.Gap(8), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_settings_gateway_title"), i18n.T("t_settings_gateway_hint"))
		gwAddr := cfg.Gateway.ListenAddr
		_, gwAddrSig := renderBoundInputDynamicPassword(p, "set-gwaddr", &gwAddr, i18n.T("t_settings_gateway_listen_placeholder"), i18n.T("t_settings_gateway_listen_a11y"), func() bool {
			m.settingsRev.Track()
			return m.privacyMask() && privacy.IsPrivateEndpoint(m.cfg().Gateway.ListenAddr)
		}, func(val string) {
			m.updateConfig(func(c *appcfg.Config) { c.Gateway.ListenAddr = val })
			m.saveConfigAsync()
		})

		ui.Show(func() bool {
			_ = gwAddrSig.Get()
			m.settingsRev.Track()
			cur := m.cfg()
			return cur.IsGatewayExposedAddr() && !cur.Gateway.RequireAuth
		}, func() {
			ui.Row().Style(style.Padding(6, 9), style.Radius(7), style.Gap(6), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35))).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))
				ui.Text(i18n.T("t_settings_gateway_exposed_warning")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning), style.Grow(1))
			})
		})
		reqAuth := cfg.Gateway.RequireAuth
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Gap(1)).Children(func() {
				ui.Text(i18n.T("t_settings_gateway_enable_auth")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))
				ui.Text(i18n.T("t_settings_gateway_enable_auth_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
			})
			reqAuthSig := uikit.BindBool(&reqAuth, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) {
					c.Gateway.RequireAuth = v
					if v && strings.TrimSpace(c.Gateway.AuthToken) == "" {
						c.Gateway.AuthToken = generateGatewayAuthToken()
					}
				})
				m.reloadGatewayPort()
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(reqAuthSig, "").Key("set-gw-auth").Label(i18n.T("t_settings_gateway_enable_auth_a11y"))
		})

		ui.Show(func() bool {
			m.settingsRev.Track()
			return m.cfg().Gateway.RequireAuth
		}, func() {
			tok := m.cfg().Gateway.AuthToken
			var tokSig *ui.Signal[string]
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
					_, tokSig = renderBoundInputDynamicPassword(p, "set-gw-tok", &tok, "adk_...", i18n.T("t_settings_gateway_api_key_a11y"), func() bool {
						m.settingsRev.Track()
						return m.privacyMask()
					}, func(val string) {
						m.updateConfig(func(c *appcfg.Config) { c.Gateway.AuthToken = val })
						m.reloadGatewayPort()
						m.saveConfigAsync()
					})
				})
				uikit.RenderPillButton(p, "gen-gw-tok", uikit.IconRefresh, i18n.T("t_settings_gateway_generate"), false, func() {
					val := generateGatewayAuthToken()
					tok = val
					if tokSig != nil {
						tokSig.Set(val)
					}
					m.updateConfig(func(c *appcfg.Config) { c.Gateway.AuthToken = val })
					m.reloadGatewayPort()
					m.saveConfigAsync()
					m.settingsRev.Bump()
				})

				ui.Show(func() bool { return tokSig != nil && strings.TrimSpace(tokSig.Get()) != "" }, func() {
					uikit.RenderCopyIconButton(p, "cp-gw-tok", i18n.T("t_settings_gateway_api_key_a11y"), tokSig.Peek(), func(lbl, _ string) {
						m.copyToClipboard(lbl, m.cfg().Gateway.AuthToken)
					})
				})
			})
		})

		ui.DynamicOn(func() struct {
			timeout int
			locale  string
		} {
			m.settingsRev.Track()
			t := m.cfg().Gateway.DefaultTimeoutSec
			if t <= 0 {
				t = 180
			}
			return struct {
				timeout int
				locale  string
			}{t, i18n.Active()}
		}, func(tk struct {
			timeout int
			locale  string
		}) {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_settings_gateway_timeout")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, sec := range []int{60, 120, 180, 300, 600} {
					val := sec
					uikit.RenderToggleChip(p, fmt.Sprintf("set-gw-to-%d", val), fmt.Sprintf("%ds", val), tk.timeout == val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.Gateway.DefaultTimeoutSec = val })
						m.reloadGatewayPort()
						m.saveConfigAsync()
					})
				}
			})
		})
		logBodies := cfg.Gateway.LogBodies
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Gap(1)).Children(func() {
				ui.Text(i18n.T("t_settings_gateway_log_bodies")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))
				ui.Text(i18n.T("t_settings_gateway_log_bodies_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
			})
			logBodiesSig := uikit.BindBool(&logBodies, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.Gateway.LogBodies = v })
				m.reloadGatewayPort()
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(logBodiesSig, "").Key("set-gw-log-bodies").Label(i18n.T("t_settings_gateway_log_bodies"))
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

		ui.DynamicOn(func() struct {
			maxSnaps int
			locale   string
		} {
			m.settingsRev.Track()
			return struct {
				maxSnaps int
				locale   string
			}{m.cfg().EffectiveMaxSnapshots(), i18n.Active()}
		}, func(sk struct {
			maxSnaps int
			locale   string
		}) {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_settings_snapshots_max_title")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, n := range []int{5, 10, 20, 30, 50} {
					val := n
					uikit.RenderToggleChip(p, fmt.Sprintf("set-max-snap-%d", val), fmt.Sprintf("%d", val), sk.maxSnaps == val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.MaxSnapshots = val })
						m.saveConfigAsync()
					})
				}
				ui.Spacer()
				ui.Text(i18n.Tf("t_settings_gateway_max_snapshots", i18n.Args{"count": sk.maxSnaps})).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
			})
		})
	})

	// 桌面集成（托盘、通知、开机自启、防休眠、全局快捷键）
	ui.Column().Style(style.Gap(8), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_settings_desktop_title"), "")
		enTray := cfg.EnableTray
		enTraySig := uikit.BindBool(&enTray, func(v bool) {
			m.updateConfig(func(c *appcfg.Config) { c.EnableTray = v })
			m.saveConfigAsync()
			m.settingsRev.Bump()
		})
		uikit.RenderTonedSwitchRowDefault(p, "set-tray", i18n.T("t_settings_desktop_enable_tray"), "", i18n.T("t_settings_desktop_enable_tray_a11y"), enTraySig, true)

		closeTray := cfg.CloseToTray
		closeTraySig := uikit.BindBool(&closeTray, func(v bool) {
			m.updateConfig(func(c *appcfg.Config) { c.CloseToTray = v })
			m.saveConfigAsync()
			m.settingsRev.Bump()
		})
		uikit.RenderTonedSwitchRowDefault(p, "set-close-tray", i18n.T("t_settings_desktop_close_to_tray"), "", i18n.T("t_settings_desktop_close_to_tray_a11y"), closeTraySig, true)

		notifyDesk := cfg.NotifyDesktop
		notifyDeskSig := uikit.BindBool(&notifyDesk, func(v bool) {
			m.updateConfig(func(c *appcfg.Config) { c.NotifyDesktop = v })
			m.saveConfigAsync()
			m.settingsRev.Bump()
		})
		uikit.RenderTonedSwitchRowDefault(p, "set-notify-desktop", i18n.T("t_term_alert_cfg_desktop"), "", i18n.T("t_term_alert_cfg_desktop"), notifyDeskSig, true)

		if !m.autoStartChecked && !m.autoStartBusy {
			m.refreshAutoStartStateAsync()
		}
		autoOn := m.autoStartEnabled
		autoOnSig := uikit.BindBool(&autoOn, func(v bool) {
			m.setAppAutoStartOnLogin(v)
			m.settingsRev.Bump()
		})
		uikit.RenderTonedSwitchRow(p, "set-autostart", i18n.T("t_shell_autostart_label"), i18n.T("t_shell_autostart_hint"), i18n.T("t_shell_autostart_label"), autoOnSig)
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek() ^ uikit.UIRev().Peek()
		}, func(_, _ uint64) {
			if autoOnSig != nil && autoOnSig.Peek() != m.autoStartEnabled {
				autoOn = m.autoStartEnabled
				autoOnSig.Set(m.autoStartEnabled)
			}
		})

		ui.DynamicOn(func() struct {
			awake  string
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				awake  string
				locale string
			}{m.cfg().NormalizedAwakeMode(), i18n.Active()}
		}, func(ak struct {
			awake  string
			locale string
		}) {
			ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.Text(i18n.T("t_shell_awake_section_mode")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, am := range []struct {
					id       string
					labelKey string
				}{
					{appcfg.AwakeModeOff, "t_shell_awake_mode_off"},
					{appcfg.AwakeModeSmart, "t_shell_awake_mode_smart"},
					{appcfg.AwakeModeAlways, "t_shell_awake_mode_always"},
				} {
					id := am.id
					uikit.RenderToggleChip(p, "set-awake-"+id, i18n.T(am.labelKey), ak.awake == id, func() {
						m.setAwakeMode(id)
					})
				}
			})
		})
		soundOn := cfg.Terminal.NotifySoundEnabled()
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text(i18n.T("t_term_alert_cfg_sound")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
			soundOnSig := uikit.BindBool(&soundOn, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.Terminal.DisableNotifySound = !v })
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(soundOnSig, "").Key("set-alert-sound").Label(i18n.T("t_term_alert_cfg_sound"))
		})
		ui.DynamicOn(func() struct {
			gsc    string
			quake  string
			locale string
		} {
			m.settingsRev.Track()
			c := m.cfg()
			return struct {
				gsc    string
				quake  string
				locale string
			}{c.GlobalShortcut, strings.TrimSpace(c.Terminal.QuakeShortcut), i18n.Active()}
		}, func(sk struct {
			gsc    string
			quake  string
			locale string
		}) {
			ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.Text(i18n.T("t_settings_desktop_global_shortcut")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, sc := range PresetGlobalShortcuts {
					val := sc.Value
					uikit.RenderToggleChip(p, "gsc-"+sc.ID, sc.DisplayLabel(), sk.gsc == val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.GlobalShortcut = val })
						m.saveConfigAsync()
					})
				}
			})
			ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_quake_shortcut")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, sc := range PresetQuakeShortcuts {
					val := sc.Value
					active := (val == "" && sk.quake == "") || (val != "" && strings.EqualFold(sk.quake, val))
					uikit.RenderToggleChip(p, "qsc-"+sc.ID, sc.DisplayLabel(), active, func() {
						m.setQuakeShortcut(val)
					})
				}
			})
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
		if !m.explorerMenuChecked && !m.explorerMenuBusy {
			m.refreshExplorerMenuStateAsync()
		}
		ui.DynamicOn(func() struct {
			reg    bool
			busy   bool
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				reg    bool
				busy   bool
				locale string
			}{m.explorerMenuRegistered, m.explorerMenuBusy, i18n.Active()}
		}, func(ek struct {
			reg    bool
			busy   bool
			locale string
		}) {
			ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(1)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						ui.Text(i18n.T("t_term_cfg_explorer_menu")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))
						if ek.reg {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_term_cfg_explorer_menu_on"))
						}
					})
					ui.Text(i18n.T("t_term_cfg_explorer_menu_label")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
				})
				btnLabel := i18n.T("t_term_cfg_explorer_menu_off")
				btnIcon := uikit.IconFolder
				if ek.reg {
					btnLabel = i18n.T("t_term_cfg_explorer_menu_on")
					btnIcon = uikit.IconCheck
				}
				uikit.RenderPillButton(p, "set-explorer-menu-toggle", btnIcon, btnLabel, ek.reg, func() {
					if !m.explorerMenuBusy {
						m.toggleExplorerContextMenu()
					}
				})
			})
		})
	})
}

// =========================================================================
// 分区 5：存储、历史备份、迁移包、WebDAV 与在线更新
// =========================================================================

func (m *Controller) renderSettingsSectionStorage(p uikit.Palette, secRad float32, secBg style.Color, showSaveBtn bool) {
	m.ensureBackupListLoaded()
	if m.runtimeUsage.CollectedAt.IsZero() && !m.storageStatsLoading {
		m.refreshStorageStatsAsync()
	}
	cfg := m.cfg()

	ui.Column().Style(style.Gap(8), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		type statsKey struct {
			totalBytes int64
			docs       int64
			backups    int
			loading    bool
			rtNano     int64
			zvec       bool
			locale     string
		}
		ui.DynamicOn(func() statsKey {
			m.settingsRev.Track()
			st := m.storageStats
			return statsKey{
				totalBytes: st.TotalDiskBytes(),
				docs:       st.IndexedDocs,
				backups:    st.BackupCount,
				loading:    m.storageStatsLoading,
				rtNano:     m.runtimeUsage.CollectedAt.UnixNano(),
				zvec:       st.ZvecActive,
				locale:     i18n.Active(),
			}
		}, func(_ statsKey) {
			st := m.storageStats
			modeText := st.Mode.Label()
			if modeText == "" && m.host != nil {
				modeText = m.host.Layout().Mode.Label()
			}
			uikit.RenderFieldLabel(p, i18n.T("t_settings_storage_title"), i18n.Tf("t_settings_storage_hint", i18n.Args{
				"mode":  modeText,
				"size":  formatByteSize(st.TotalDiskBytes()),
				"count": st.BackupCount,
			}))
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_settings_storage_cache_hit", i18n.Args{"pct": fmt.Sprintf("%.0f", st.Cache.HitRatio()*100)}))
			})
			m.renderStorageUsageBreakdown(p, st)
		})

		detCache := cfg.Storage.EnableDetailCache
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Text(i18n.T("t_settings_storage_detail_cache")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
			detCacheSig := uikit.BindBool(&detCache, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.Storage.EnableDetailCache = v })
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(detCacheSig, "").Key("set-det-cache").Label(i18n.T("t_settings_storage_detail_cache_a11y"))
		})
		enZvec := cfg.Storage.EnableZvec
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Gap(1)).Children(func() {
				ui.Text(i18n.T("t_settings_storage_enable_zvec")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text))
				ui.Text(i18n.T("t_settings_storage_enable_zvec_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
			})
			enZvecSig := uikit.BindBool(&enZvec, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.Storage.EnableZvec = v })
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(enZvecSig, "").Key("set-st-zvec").Label(i18n.T("t_settings_storage_enable_zvec"))
		})

		ui.DynamicOn(func() struct {
			archiveDays int
			maxBk       int
			locale      string
		} {
			m.settingsRev.Track()
			c := m.cfg()
			ad := c.Storage.ArchiveAfterDays
			if ad <= 0 {
				ad = 30
			}
			mb := c.Storage.MaxBackups
			if mb <= 0 {
				mb = 10
			}
			return struct {
				archiveDays int
				maxBk       int
				locale      string
			}{ad, mb, i18n.Active()}
		}, func(sk struct {
			archiveDays int
			maxBk       int
			locale      string
		}) {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_settings_storage_archive_days")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, d := range []int{7, 30, 90, 180} {
					val := d
					uikit.RenderToggleChip(p, fmt.Sprintf("set-arch-d-%d", val), i18n.Tf("t_settings_storage_days_unit", i18n.Args{"days": val}), sk.archiveDays == val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.Storage.ArchiveAfterDays = val })
						m.saveConfigAsync()
					})
				}
			})
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_settings_storage_max_backups")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				for _, n := range []int{3, 5, 10, 20} {
					val := n
					uikit.RenderToggleChip(p, fmt.Sprintf("set-max-bk-%d", val), fmt.Sprintf("%d", val), sk.maxBk == val, func() {
						m.updateConfig(func(c *appcfg.Config) { c.Storage.MaxBackups = val })
						m.saveConfigAsync()
					})
				}
			})
		})

		ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, "set-bk-now", uikit.IconDownload, i18n.T("t_settings_storage_backup_now"), false, func() {
				m.createManualBackupAsync()
				m.settingsRev.Bump()
			})
			uikit.RenderPillButton(p, "set-compact", uikit.IconRefresh, i18n.T("t_settings_storage_compact"), false, func() {
				m.compactStorageAsync()
				m.settingsRev.Bump()
			})
			uikit.RenderPillButton(p, "set-rebuild-search", uikit.IconSparkle, i18n.T("t_settings_storage_rebuild_search"), false, func() {
				m.requestRebuildSearchIndex()
				uikit.MarkScopedUpdate()
			})
			uikit.RenderPillButton(p, "set-archive", uikit.IconDownload, i18n.T("t_settings_storage_archive_parquet"), false, func() {
				m.archiveAnalyticsAsync()
				m.settingsRev.Bump()
			})
			uikit.RenderPillButton(p, "set-open-data", uikit.IconFolder, i18n.T("t_settings_storage_open_data_dir"), false, func() {
				m.openAppDataFolder()
				uikit.MarkScopedUpdate()
			})
			uikit.RenderDangerAction(p, "set-reset-data", uikit.IconTrash, i18n.T("t_settings_storage_reset_btn"), func() {
				m.requestResetAppDataAndRelaunch()
				uikit.MarkScopedUpdate()
			})
		})

		// 历史数据备份包列表（SHA256 校验 + 二次确认一键还原）
		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
		type bkListKey struct {
			count     int
			firstID   string
			loading   bool
			restoring bool
			busyDir   string
			errMsg    string
			verCount  int
			verOK     int
			locale    string
		}
		ui.DynamicOn(func() bkListKey {
			m.settingsRev.Track()
			firstID := ""
			if len(m.backups) > 0 {
				firstID = m.backups[0].ID
			}
			verOK := 0
			for _, v := range m.backupVerify {
				if v.OK {
					verOK++
				}
			}
			return bkListKey{
				count:     len(m.backups),
				firstID:   firstID,
				loading:   m.backupsLoading,
				restoring: m.backupRestoring,
				busyDir:   m.backupBusyDir,
				errMsg:    m.backupErr,
				verCount:  len(m.backupVerify),
				verOK:     verOK,
				locale:    i18n.Active(),
			}
		}, func(_ bkListKey) {
			ui.Column().Style(style.Gap(7)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
					ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_settings_backup_list_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d", len(m.backups)))
					ui.Spacer()
					uikit.RenderPillButton(p, "set-bk-refresh", uikit.IconRefresh, i18n.T("t_settings_backup_btn_refresh"), false, func() {
						m.refreshBackupListAsync()
						m.settingsRev.Bump()
					})
				})

				if m.backupRestoring {
					ui.Row().Style(style.Padding(7, 10), style.Radius(7), style.Gap(6), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35))).Children(func() {
						ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))
						ui.Text(i18n.T("t_settings_backup_restoring")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning))
					})
				}

				if m.backupErr != "" {
					ui.Text(m.backupErr).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
				}

				if m.backupsLoading && len(m.backups) == 0 {
					ui.Text(i18n.T("t_settings_backup_loading")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				} else if len(m.backups) == 0 {
					ui.Text(i18n.T("t_settings_backup_empty")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				} else {
					for idx, bk := range m.backups {
						bkCopy := bk
						isBusy := m.backupBusyDir == bkCopy.DirPath || m.backupRestoring
						verState, hasVer := m.backupVerify[bkCopy.DirPath]

						ui.Column().Key(fmt.Sprintf("set-bk-row-%d-%s", idx, bkCopy.ID)).Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(5), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(2)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
										ui.Text(m.formatDateTimeWithTZ(bkCopy.CreatedAt)).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true))
										uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, formatBackupReason(bkCopy.Reason))
										if bkCopy.AppVersion != "" {
											uikit.RenderTinyTag(p, p.Card, p.TextSecondary, "v"+strings.TrimPrefix(bkCopy.AppVersion, "v"))
										}
										if hasVer {
											if verState.OK {
												uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_settings_backup_verified_ok"))
											} else {
												uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_settings_backup_verified_fail"))
											}
										}
									})
									meta := i18n.Tf("t_settings_backup_row_meta", i18n.Args{
										"size":  formatByteSize(bkCopy.TotalBytes),
										"files": len(bkCopy.Files),
										"id":    bkCopy.ID,
									})
									ui.Text(meta).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
								})
								ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
									verifyLbl := i18n.T("t_settings_backup_btn_verify")
									if m.backupBusyDir == bkCopy.DirPath && !m.backupRestoring {
										verifyLbl = i18n.T("t_settings_backup_verifying")
									}
									uikit.RenderPillButton(p, fmt.Sprintf("set-bk-ver-%d", idx), uikit.IconShield, verifyLbl, false, func() {
										if !isBusy {
											m.verifyBackupAsync(bkCopy.DirPath)
											m.settingsRev.Bump()
										}
									})
									uikit.RenderPillButton(p, fmt.Sprintf("set-bk-rst-%d", idx), uikit.IconHistory, i18n.T("t_settings_backup_btn_restore"), false, func() {
										if !isBusy {
											m.requestRestoreBackup(bkCopy)
											uikit.MarkScopedUpdate()
										}
									})
								})
							})
							if hasVer && !verState.OK && verState.ErrMsg != "" {
								ui.Text(verState.ErrMsg).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger))
							}
						})
					}
				}
			})
		})
	})

	// 自定义配置文件纳管入口
	ui.Column().Style(style.Gap(8), style.Padding(10, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_settings_custom_configs_title"), i18n.T("t_settings_custom_configs_hint"))
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					return i18n.Tf("t_settings_custom_configs_count", i18n.Args{"count": len(m.cfg().CustomConfigs)})
				}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
			})
			ui.Spacer()
			uikit.RenderPrimaryAction(p, "set-open-custom-cfgs", uikit.IconSliders, i18n.T("t_settings_custom_configs_btn_manage"), func() {
				m.openCustomConfigManager()
			})
		})
	})

	// 跨机加密配置迁移包（.agentdeck_bundle）
	m.renderSettingsSyncBundleCard(p, secRad, secBg)

	// WebDAV 无服务器加密云同步
	m.renderSettingsWebDAVSyncCard(p, secRad, secBg)

	// 应用内平滑更新与在线规则源
	m.renderSettingsUpdaterCard(p, secRad, secBg, showSaveBtn)
}

func (m *Controller) renderStorageUsageBreakdown(p uikit.Palette, st storage.HubStats) {
	type usageItem struct {
		id         string
		labelKey   string
		subDirHint string
		subDirPath string
		meta       string
		bytes      int64
		color      style.Color
		warnHigh   bool
		actionKey  string
		onAction   func()
	}

	var layout appcfg.DataLayout
	if m.host != nil {
		layout = m.host.Layout()
	}
	total := st.TotalDiskBytes()
	items := []usageItem{
		{
			id:         "search",
			labelKey:   "t_settings_storage_cat_search",
			subDirHint: "search/",
			subDirPath: layout.SearchDir,
			meta:       i18n.Tf("t_settings_storage_usage_docs", i18n.Args{"count": st.IndexedDocs}),
			bytes:      st.SearchBytes,
			color:      p.Warning,
			warnHigh:   st.SearchBytes >= 100*1024*1024,
			actionKey:  "t_settings_storage_rebuild_search",
			onAction:   m.requestRebuildSearchIndex,
		},
		{
			id:         "core",
			labelKey:   "t_settings_storage_cat_core",
			subDirHint: "core/",
			subDirPath: layout.CoreDir,
			bytes:      st.CoreBytes,
			color:      p.Accent,
		},
		{
			id:         "kv",
			labelKey:   "t_settings_storage_cat_kv",
			subDirHint: "kv/",
			subDirPath: layout.KVDir,
			bytes:      st.KVBytes,
			color:      p.Cyan,
			actionKey:  "t_settings_storage_compact",
			onAction:   m.compactStorageAsync,
		},
		{
			id:         "analytics",
			labelKey:   "t_settings_storage_cat_analytics",
			subDirHint: "analytics/",
			subDirPath: layout.AnalyticsDir,
			bytes:      st.AnalyticsBytes,
			color:      p.Purple,
			actionKey:  "t_settings_storage_archive_parquet",
			onAction:   m.archiveAnalyticsAsync,
		},
		{
			id:         "backups",
			labelKey:   "t_settings_storage_cat_backups",
			subDirHint: "backups/",
			subDirPath: layout.BackupsDir,
			meta:       fmt.Sprintf("%d", st.BackupCount),
			bytes:      st.BackupsBytes,
			color:      p.Success,
		},
		{
			id:         "snapshots",
			labelKey:   "t_settings_storage_cat_snapshots",
			subDirHint: "snapshots/",
			subDirPath: layout.SnapshotsDir,
			bytes:      st.SnapshotsBytes,
			color:      p.TextSecondary,
		},
		{
			id:         "logs",
			labelKey:   "t_settings_storage_cat_logs",
			subDirHint: "logs/",
			subDirPath: layout.LogsDir,
			bytes:      st.LogsBytes,
			color:      p.Danger,
		},
	}
	if st.OtherBytes > 0 {
		items = append(items, usageItem{
			id:         "other",
			labelKey:   "t_settings_storage_cat_other",
			subDirHint: "config / cache / tmp",
			subDirPath: layout.Root,
			bytes:      st.OtherBytes,
			color:      p.TextMuted,
		})
	}

	ui.Column().Key("set-usage-card").Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(8), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		// 标题栏 + 总占用 + 刷新按钮
		ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconDisk).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))

			ui.Text(i18n.T("t_settings_storage_usage_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, formatByteSize(total))
			uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_settings_storage_usage_docs", i18n.Args{"count": st.IndexedDocs}))
			ui.Spacer()
			uikit.RenderPillButton(p, "set-usage-refresh", uikit.IconRefresh, i18n.T("t_settings_storage_usage_refresh"), m.storageStatsLoading, func() {
				m.refreshStorageStatsAsync()
			})

		})

		// 彩色分段占比条

		ui.Row().Key("set-usage-bar").Style(style.Width(style.Fill), style.Height(10), style.Radius(5), style.Gap(1), style.Overflow(style.Clip), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			if total > 0 {
				minSlice := float32(total) * 0.012

				for _, it := range items {
					if it.bytes <= 0 {
						continue
					}
					w := float32(it.bytes)
					if w < minSlice {
						w = minSlice
					}

					ui.Box().Key("seg-"+it.id).Style(style.Grow(w), style.Height(style.Fill), style.Background(it.color))
				}
			}
		})

		// 分项明细行
		ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {

			for _, it := range items {
				item := it
				pct := 0.0
				if total > 0 && item.bytes > 0 {
					pct = float64(item.bytes) * 100.0 / float64(total)
				}
				rowBg := p.Card
				rowBorder := p.Border
				if item.warnHigh {
					rowBg = p.WarningSoft
					rowBorder = p.Warning.Alpha(0.45)
				}

				ui.Row().Key("set-usage-row-"+item.id).Style(style.Width(style.Fill), style.Padding(6, 9), style.Radius(7), style.Gap(8), style.Align(style.Center), style.Wrap(true), style.Background(rowBg), style.BorderWidth(1), style.BorderColor(rowBorder)).Children(func() {

					ui.Box().Style(uikit.SizeAttr(8, 8), style.Radius(4), style.Background(item.color), style.NoShrink(true))
					ui.Column().Style(style.Grow(1), style.MinWidth(160), style.Gap(1)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

							ui.Text(i18n.T(item.labelKey)).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))

							ui.Text(item.subDirHint).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true))
							if item.meta != "" {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, item.meta)
							}
						})
					})
					ui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {

						ui.Textf("%.1f%%", pct).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
						sizeColor := p.Text
						if item.warnHigh {
							sizeColor = p.Warning
						}

						ui.Text(formatByteSize(item.bytes)).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(sizeColor), style.SingleLine(true))
						if item.actionKey != "" && item.onAction != nil {
							uikit.RenderPillButton(p, "set-usage-act-"+item.id, uikit.IconSparkle, i18n.T(item.actionKey), false, func() {
								item.onAction()
							})

						}
						uikit.RenderPillButton(p, "set-usage-open-"+item.id, uikit.IconFolder, i18n.T("t_about_btn_open"), false, func() {
							m.openStorageSubDir(item.subDirPath)
						})

					})
				})
			}
		})

		// 当前进程轻量资源快照（按需采集，零常驻轮询）
		rt := m.runtimeUsage

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
		ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

				ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Cyan), style.NoShrink(true))

				ui.Text(i18n.T("t_settings_storage_runtime_title")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))

				if !rt.CollectedAt.IsZero() {

					ui.Text(rt.CollectedAt.Format("15:04:05")).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.TextColor(p.TextMuted))
				}
			})
			cacheVal := fmt.Sprintf("%.0f%%", st.Cache.HitRatio()*100)
			if st.Cache.ByteUsedBytes > 0 {
				cacheVal += " · " + formatByteSize(int64(st.Cache.ByteUsedBytes))
			}
			metrics := []struct {
				id       string
				labelKey string
				value    string
				accent   style.Color
			}{
				{"heap", "t_settings_storage_runtime_heap", formatByteSize(int64(rt.HeapAllocBytes)), p.Accent},
				{"sys", "t_settings_storage_runtime_sys", formatByteSize(int64(rt.SysBytes)), p.Cyan},
				{"goroutines", "t_settings_storage_runtime_goroutines", fmt.Sprintf("%d", rt.Goroutines), p.Purple},
				{"cache", "t_settings_storage_runtime_cache", cacheVal, p.Success},
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true)).Children(func() {

				for _, mt := range metrics {

					ui.Column().Key("set-rt-"+mt.id).Style(style.Grow(1), style.MinWidth(120), style.Padding(6, 9), style.Gap(2), style.Radius(7), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

						ui.Text(i18n.T(mt.labelKey)).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted), style.SingleLine(true))

						ui.Text(mt.value).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(mt.accent), style.SingleLine(true))
					})
				}
			})
		})
	})
}

func (m *Controller) renderSettingsSyncBundleCard(p uikit.Palette, secRad float32, secBg style.Color) {
	sb := &m.syncBundle

	ui.Column().Style(style.Gap(9), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_sync_bundle_card_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, "AES-256-GCM")
		})

		ui.Text(i18n.T("t_sync_bundle_card_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))

		// 导出区
		ui.Column().Style(style.Gap(6), style.Padding(9, 10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			ui.Text(i18n.T("t_sync_bundle_btn_export")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(180)).Children(func() {
					uikit.RenderStyledInput(p, "sync-exp-pass", &sb.ExportPassphrase, i18n.T("t_sync_bundle_passphrase_placeholder"), i18n.T("t_sync_bundle_passphrase_label"), true)
				})
				uikit.RenderPrimaryAction(p, "sync-exp-btn", uikit.IconDownload, i18n.T("t_sync_bundle_btn_export"), func() {
					if !sb.ExportBusy {
						m.exportSyncBundleAsync()
						m.settingsRev.Bump()
					}
				})
			})
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Text(i18n.T("t_sync_bundle_include_secrets")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1))
				expSecSig := uikit.BindBool(&sb.ExportIncludeSecrets, func(bool) { m.settingsRev.Bump() })
				ui.Switch(expSecSig, "").Key("sync-exp-sec").Label(i18n.T("t_sync_bundle_include_secrets"))
			})
			ui.Show(func() bool {
				m.settingsRev.Track()
				return sb.ExportLastPath != ""
			}, func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					return m.maskPath(sb.ExportLastPath) + " (" + formatByteSize(sb.ExportLastSize) + ")"
				}).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Success), style.SingleLine(true))
			})
			ui.Show(func() bool {
				m.settingsRev.Track()
				return sb.ExportLastErr != ""
			}, func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					return m.maskFreeText(sb.ExportLastErr)
				}).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger))
			})
		})

		// 导入与预览区
		ui.Column().Style(style.Gap(6), style.Padding(9, 10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			ui.Text(i18n.T("t_sync_bundle_btn_pick_import")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			renderBoundInputDynamicPassword(p, "sync-imp-path", &sb.ImportFilePath, "*"+syncbundle.BundleFileExtension, i18n.T("t_sync_bundle_import_dialog_title"), func() bool {
				m.settingsRev.Track()
				return m.privacyMask() && strings.TrimSpace(sb.ImportFilePath) != "" && privacy.MaskPath(sb.ImportFilePath) != sb.ImportFilePath
			}, func(string) {
				m.onImportFilePathChanged()
				m.settingsRev.Bump()
			})
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(180)).Children(func() {
					uikit.RenderStyledInput(p, "sync-imp-pass", &sb.ImportPassphrase, i18n.T("t_sync_bundle_passphrase_placeholder"), i18n.T("t_sync_bundle_passphrase_label"), true)
				})
				uikit.RenderPillButton(p, "sync-imp-inspect", uikit.IconSearch, i18n.T("t_sync_bundle_btn_decrypt_preview"), false, func() {
					if !sb.ImportBusy {
						m.inspectSyncBundleAsync()
						m.settingsRev.Bump()
					}
				})
				ui.Show(func() bool {
					m.settingsRev.Track()
					return sb.ImportSummary != nil
				}, func() {
					uikit.RenderPrimaryAction(p, "sync-imp-modal", uikit.IconCheck, i18n.T("t_sync_bundle_btn_apply_confirm"), func() {
						m.OpenSyncBundleModal()
					})
				})
			})
			ui.Show(func() bool {
				m.settingsRev.Track()
				return sb.ImportErr != ""
			}, func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					return m.maskFreeText(sb.ImportErr)
				}).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger))
			})
		})
	})
}

func (m *Controller) renderSettingsWebDAVSyncCard(p uikit.Palette, secRad float32, secBg style.Color) {
	m.ensureWebDAVPasswordLoaded()
	sb := &m.syncBundle
	cfg := m.cfg()
	wd := cfg.WebDAVSync

	ui.Column().Style(style.Gap(8), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Cyan), style.NoShrink(true))
			ui.Text(i18n.T("t_sync_webdav_card_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
			ui.DynamicOn(func() struct {
				status string
				ok     bool
			} {
				m.settingsRev.Track()
				return struct {
					status string
					ok     bool
				}{sb.WebDAVStatus, sb.WebDAVStatusOK}
			}, func(sk struct {
				status string
				ok     bool
			}) {
				if sk.status != "" {
					bg, fg := p.DangerSoft, p.Danger
					if sk.ok {
						bg, fg = p.SuccessSoft, p.Success
					}
					uikit.RenderBadge(p, bg, fg, sk.status)
				}
			})
		})

		ui.Text(i18n.T("t_sync_webdav_card_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))

		urlVal := wd.URL
		renderBoundInputDynamicPassword(p, "wd-url", &urlVal, "https://dav.example.com/dav/", "WebDAV URL", func() bool {
			m.settingsRev.Track()
			return m.privacyMask() && strings.TrimSpace(m.cfg().WebDAVSync.URL) != ""
		}, func(val string) {
			m.updateConfig(func(c *appcfg.Config) { c.WebDAVSync.URL = val })
			m.saveConfigAsync()
		})
		userVal := wd.Username
		remPath := wd.RemotePath
		var wdPassSig *ui.Signal[string]
		ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(150)).Children(func() {
				renderBoundInputDynamicPassword(p, "wd-user", &userVal, "username", "WebDAV Username", func() bool {
					m.settingsRev.Track()
					return m.privacyMask() && strings.TrimSpace(m.cfg().WebDAVSync.Username) != ""
				}, func(val string) {
					m.updateConfig(func(c *appcfg.Config) { c.WebDAVSync.Username = val })
					m.saveConfigAsync()
				})
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(150)).Children(func() {
				_, wdPassSig = renderBoundInputSig(p, "wd-pass", &sb.WebDAVPassword, "password / app token", "WebDAV Password", true, func(string) {
					sb.WebDAVPasswordDirty = true
				})
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(160)).Children(func() {
				renderBoundInput(p, "wd-rpath", &remPath, "/agent_deck/sync.agentdeck_bundle", "WebDAV Remote Path", false, func(val string) {
					m.updateConfig(func(c *appcfg.Config) { c.WebDAVSync.RemotePath = val })
					m.saveConfigAsync()
				})
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek() ^ uikit.UIRev().Peek()
		}, func(_, _ uint64) {
			if wdPassSig != nil && !sb.WebDAVPasswordDirty && wdPassSig.Peek() != sb.WebDAVPassword {
				wdPassSig.Set(sb.WebDAVPassword)
			}
		})

		ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, "wd-test", uikit.IconRefresh, i18n.T("t_sync_webdav_btn_test"), false, func() {
				if !sb.WebDAVBusy {
					m.testWebDAVSyncAsync()
					m.settingsRev.Bump()
				}
			})
			uikit.RenderPrimaryAction(p, "wd-push", uikit.IconDownload, i18n.T("t_sync_webdav_btn_push"), func() {
				if !sb.WebDAVBusy {
					m.pushWebDAVBundleAsync()
					m.settingsRev.Bump()
				}
			})
			uikit.RenderPillButton(p, "wd-pull", uikit.IconRefresh, i18n.T("t_sync_webdav_btn_pull"), false, func() {
				if !sb.WebDAVBusy {
					m.pullWebDAVBundleAsync()
					m.settingsRev.Bump()
				}
			})
		})
	})
}

func (m *Controller) renderSettingsUpdaterCard(p uikit.Palette, secRad float32, secBg style.Color, showSaveBtn bool) {
	cfg := m.cfg()

	ui.Column().Style(style.Gap(8), style.Padding(11, 12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Icon(uikit.IconDownload).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_settings_updater_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, updater.DisplayVersion())
		})
		autoCheck := cfg.Updater.AutoCheck
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Text(i18n.T("t_settings_updater_auto_check")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
			autoCheckSig := uikit.BindBool(&autoCheck, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.Updater.AutoCheck = v })
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(autoCheckSig, "").Key("set-upd-auto").Label(i18n.T("t_settings_updater_auto_check"))
		})
		autoDownload := cfg.Updater.EffectiveAutoDownload()
		ui.Row().Style(style.Align(style.Center)).Children(func() {
			ui.Text(i18n.T("t_settings_updater_auto_download")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
			autoDLSig := uikit.BindBool(&autoDownload, func(v bool) {
				m.updateConfig(func(c *appcfg.Config) { c.Updater.SetAutoDownload(v) })
				m.saveConfigAsync()
				m.settingsRev.Bump()
			})
			ui.Switch(autoDLSig, "").Key("set-upd-auto-dl").Label(i18n.T("t_settings_updater_auto_download"))
		})
		feedURL := cfg.Updater.FeedURL
		renderBoundInputDynamicPassword(p, "set-upd-feed", &feedURL, "https://.../latest.json", i18n.T("t_settings_updater_title"), func() bool {
			m.settingsRev.Track()
			return m.privacyMask() && privacy.IsPrivateEndpoint(m.cfg().Updater.FeedURL)
		}, func(val string) {
			m.updateConfig(func(c *appcfg.Config) { c.Updater.FeedURL = val })
			m.saveConfigAsync()
		})
		uikit.RenderFieldLabel(p, i18n.T("t_settings_sec_advisories_label"), i18n.T("t_settings_sec_advisories_hint"))
		secFeedURL := cfg.SecurityAdvisoriesURL
		renderBoundInputDynamicPassword(p, "set-sec-adv-feed", &secFeedURL, "https://.../security_advisories.json", i18n.T("t_settings_sec_advisories_label"), func() bool {
			m.settingsRev.Track()
			return m.privacyMask() && privacy.IsPrivateEndpoint(m.cfg().SecurityAdvisoriesURL)
		}, func(val string) {
			m.updateConfig(func(c *appcfg.Config) { c.SecurityAdvisoriesURL = val })
			m.saveConfigAsync()
		})

		type updStateKey struct {
			rev         uint64
			privacyMask bool
			locale      string
		}
		ui.DynamicOn(func() updStateKey {
			m.settingsRev.Track()
			return updStateKey{
				rev:         m.appUpdate.rev,
				privacyMask: m.privacyMask(),
				locale:      i18n.Active(),
			}
		}, func(_ updStateKey) {
			snap := m.Snapshot()
			ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
				checkLbl := i18n.T("t_settings_updater_check_now")
				if snap.Phase == host.AppUpdateChecking {
					checkLbl = i18n.T("t_settings_updater_checking")
				}
				uikit.RenderPillButton(p, "set-upd-check", uikit.IconRefresh, checkLbl, false, func() {
					m.CheckNow(true)
				})
				switch snap.Phase {
				case host.AppUpdateAvailable:
					uikit.RenderPrimaryAction(p, "set-upd-download", uikit.IconDownload, i18n.T("t_settings_updater_download_now"), func() {
						m.StartDownload()
					})
				case host.AppUpdateReady:
					uikit.RenderPrimaryAction(p, "set-upd-restart", uikit.IconRefresh, i18n.T("t_settings_updater_restart_now"), func() {
						m.ApplyAndRestart()
					})
				case host.AppUpdateDownloading:
					uikit.RenderPillButton(p, "set-upd-cancel", uikit.IconClose, i18n.T("t_settings_updater_cancel_download"), false, func() {
						m.CancelDownload()
					})
				}
				uikit.RenderPillButton(p, "set-upd-modal", uikit.IconInfo, i18n.T("t_settings_updater_open_modal"), false, func() {
					m.OpenUpdateModal()
				})
				if showSaveBtn {
					ui.Spacer()
					uikit.RenderPrimaryAction(p, "set-st-save", uikit.IconCheck, i18n.T("t_settings_save_button"), func() {
						m.commitWindowSizeInputs(false)
						m.pushToast(i18n.T("t_settings_saved_toast"), "", "success")
					})
				}
			})

			switch snap.Phase {
			case host.AppUpdateDownloading:
				ui.Text(i18n.Tf("t_settings_updater_downloading", i18n.Args{"pct": snap.Percent})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Accent))
			case host.AppUpdateReady:
				ui.Text(i18n.Tf("t_settings_updater_ready_title", i18n.Args{"version": snap.LatestVersion})).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Success))
			case host.AppUpdateApplying:
				ui.Text(i18n.T("t_settings_updater_status_applying")).Style(style.FontSize(p.FS(11)), style.TextColor(p.Accent))
			}

			if snap.Error != "" {
				ui.Text(m.maskFreeText(snap.Error)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger))
			}
		})
	})
}

func (m *Controller) renderSyncBundleModal(p uikit.Palette) {
	c := ui.Current()
	sb := &m.syncBundle
	winSize := c.Size()
	modalWidthAttr := style.Dynamic(func() style.Attr {
		winW := winSize.Get().Width
		modalW := float32(560)
		if winW > 0 && winW-32 < modalW {
			modalW = max(340, winW-32)
		}
		return style.Of(style.Width(modalW), style.MaxWidth(modalW))
	})
	ui.Show(func() bool {
		m.modalRev.Track()
		return !m.shutDown && m.syncBundleModalOpen
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock(overlaySyncBundleModal, uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					if !sb.ImportApplying {
						m.syncBundleModalOpen = false
						m.modalRev.Bump()
					}
				}),
				Busy: func() bool {
					m.modalRev.Track()
					return sb.ImportApplying
				},
			})
			back := ui.Box().Key("sync-bundle-modal-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(49), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 49)
			ui.Column().Key("sync-bundle-modal-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(50), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("sync-bundle-modal-card").Selectable().Style(modalWidthAttr, style.Padding(16), style.Gap(12)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_sync_bundle_card_title"))
				uikit.StyleFloatingPanel(card, p, 14, false)
				mask.BindPanel(card)
				card.Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_sync_bundle_card_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "sync-modal-close", uikit.IconClose, i18n.T("t_common_close_esc"), false, func() {
							m.syncBundleModalOpen = false
							m.modalRev.Bump()
						})
					})

					ui.DynamicOn(func() struct {
						hasSum      bool
						hasPayload  bool
						applying    bool
						privacyMask bool
						locale      string
					} {
						m.modalRev.Track()
						m.settingsRev.Track()
						return struct {
							hasSum      bool
							hasPayload  bool
							applying    bool
							privacyMask bool
							locale      string
						}{sb.ImportSummary != nil, sb.ImportPayload != nil, sb.ImportApplying, m.privacyMask(), i18n.Active()}
					}, func(_ struct {
						hasSum      bool
						hasPayload  bool
						applying    bool
						privacyMask bool
						locale      string
					}) {
						if sb.ImportSummary != nil {
							sum := sb.ImportSummary
							machineHint := firstNonEmpty(sum.MachineHint, "AgentDeck")
							if m.privacyMask() && strings.TrimSpace(sum.MachineHint) != "" {
								machineHint = privacy.MaskAccount(sum.MachineHint)
							}
							ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, machineHint)
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, "v"+strings.TrimPrefix(sum.AppVersion, "v"))
								uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, m.formatDateTimeWithTZ(sum.CreatedAt))
							})

							ui.Column().Style(style.Gap(6), style.Padding(10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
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
									oCopy := o
									ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
										ui.Text(oCopy.label).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
										uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("%d", oCopy.count))
										optSig := uikit.BindBool(oCopy.val, func(bool) { m.modalRev.Bump() })
										ui.Switch(optSig, "").Key(oCopy.key).Label(oCopy.label)
									})
								}
							})
						} else {
							ui.Text(i18n.T("t_sync_err_bundle_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
						}
						ui.Row().Style(style.Justify(style.End), style.Gap(8)).Children(func() {
							uikit.RenderPillButton(p, "sync-modal-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								m.syncBundleModalOpen = false
								m.modalRev.Bump()
							})
							if sb.ImportPayload != nil {
								uikit.RenderPrimaryAction(p, "sync-modal-apply", uikit.IconCheck, i18n.T("t_sync_bundle_btn_apply_confirm"), func() {
									if !sb.ImportApplying {
										m.applySyncBundleAsync()
										m.modalRev.Bump()
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

func (m *Controller) renderThemeSwatchChip(p uikit.Palette, meta uikit.ThemePresetMeta, active bool, onClick func()) {
	name := uikit.ThemePresetName(meta.ID)
	var stateAttr style.Attr
	if active {
		stateAttr = style.Of(style.Background(p.AccentSoft), style.BorderWidth(1.5), style.BorderColor(p.Accent))
	} else {
		stateAttr = style.Of(style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border), style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong)))
	}

	btn := ui.ButtonBase().Key("thp-"+meta.ID).Style(style.MinHeight(29), style.Padding(4, 9), style.Radius(p.ControlRadius), style.Align(style.Center), style.Gap(6), style.Cursor(style.CursorPointer), style.NoShrink(true), stateAttr).Label(i18n.Tf("t_settings_theme_swatch_a11y", i18n.Args{"name": name}))
	fg := p.TextSecondary
	weight := 500
	if active {
		fg = p.Accent
		weight = 700
	}
	btn.Children(func() {
		ui.Row().Style(uikit.SizeAttr(22, 14), style.Radius(4), style.Background(meta.PreviewBg), style.BorderWidth(1), style.BorderColor(p.BorderStrong.Alpha(0.65)), style.Padding(2), style.Gap(2), style.Align(style.Center), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
			ui.Box().Style(style.Width(7), style.Height(style.Fill), style.Radius(2), style.Background(meta.PreviewCard))
			ui.Box().Style(uikit.SizeAttr(8, 8), style.Radius(99), style.Background(meta.PreviewAccent))
		})
		ui.Text(name).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(weight))), style.TextColor(fg), style.SingleLine(true))
	})
	btn.OnClick(uikit.Action(onClick))
}
