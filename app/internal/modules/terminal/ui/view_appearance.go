package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// renderTerminalAppearanceDrawer 渲染滑出式「终端外观与配色中心」抽屉（600+ 主题库 + 多终端导入 + 全量系统字体与排版精调）
func (m *Module) renderTerminalAppearanceDrawer(c *ui.Context, p uikit.Palette) {
	topOffset := max(c.TitleBar().Bottom, topBarHeight) + 8
	winW, _ := c.Size()
	panelW := m.kvLabelWidth(500, 524)
	if winW > 0 && winW-24 < panelW {
		panelW = max(float32(340), winW-24)
	}
	shadowX := float32(-8)
	motion := uikit.DrawerMotion
	if m.isRTL() {
		shadowX = 8
		motion = uikit.DrawerMotionRTL
	}
	cfg := m.cfg()
	ui.Overlay(c, func() {
		ui.Box(c.Key("term-appearance-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(23).Children(func() {
			if !m.ws.Appearance.Open {
				return
			}
			back := ui.Box(c.Key("term-appearance-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.ws.Appearance.Open = false
			}

			panel := ui.Column(c.Key("term-appearance-panel")).Absolute().Top(topOffset).End(10).Bottom(10).Width(panelW).
				Radius(13).Background(p.Drawer).Border(1, p.BorderStrong).Clip().
				InsetShadow(0, 1, 0, 0, p.InnerGlow).
				Shadow(shadowX, 12, 32, 0, p.ShadowDrawer).ZIndex(2).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_terminal_appearance_title")).
				Transition(motion)

			panel.Children(func() {
				ui.Row(c).Unselectable().Height(topBarHeight).Shrink(0).Padding(0, 14, 0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconPalette).Size(15.5, 15.5).TextColor(p.Accent).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, i18n.T("t_terminal_appearance_title")).FontSize(13.5).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						ui.Text(c, fmt.Sprintf("%s · %s %.1f", m.currentThemeLabel(), termkit.PrimaryFontName(cfg.Terminal.FontFamily), cfg.Terminal.FontSize)).
							FontSize(10.5).TextColor(p.TextMuted).SingleLine()
					})
					if uikit.RenderIconButton(c, p, "close-term-app", uikit.IconClose, i18n.T("t_terminal_action_close_esc"), false) {
						m.ws.Appearance.Open = false
					}
				})
				ui.Box(c).Height(1).FillWidth().Background(p.Divider)
				m.RenderAppearanceBody(c, p)
			})
		})
	})
}

// RenderAppearanceBody 渲染可复用的终端外观主体（实时预览 + 主题/字体/交互三页签与虚拟滚动列表）。
func (m *Module) RenderAppearanceBody(c *ui.Context, p uikit.Palette) {
	m.ensureTerminalAppearanceReady()

	m.renderTerminalLivePreviewBox(c, p)
	ui.Box(c).Height(1).FillWidth().Background(p.Divider)

	catalog := m.ensureThemeCatalogBuilt()
	ui.Row(c).Unselectable().Height(38).Shrink(0).Padding(0, 14).Gap(6).
		Background(p.Card).AlignItems(ui.Center).Children(func() {
		tabs := []struct {
			idx   int
			label string
			badge string
		}{
			{0, i18n.T("t_terminal_appearance_tab_themes"), fmt.Sprintf("%d", len(catalog))},
			{1, i18n.T("t_terminal_appearance_tab_fonts"), fmt.Sprintf("%d", len(m.ws.SystemFonts))},
			{2, i18n.T("t_terminal_appearance_tab_interaction"), ""},
		}
		for _, tb := range tabs {
			active := m.ws.Appearance.Tab == tb.idx
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("tapp-tab-%d", tb.idx))).Height(28).Padding(0, 10).Radius(7).
				AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(tb.label)
			if active {
				btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
			} else if btn.Hovered() {
				btn.Background(p.SurfaceSub)
			}
			fg := p.TextSecondary
			fw := 500
			if active {
				fg = p.Accent
				fw = 600
			}
			btn.Children(func() {
				ui.Text(c, tb.label).FontSize(12).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
				if tb.badge != "" && tb.badge != "0" {
					ui.Box(c).Padding(0, 5).Radius(99).Background(p.SurfaceSub).Children(func() {
						ui.Text(c, tb.badge).FontSize(9.5).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(fg).SingleLine()
					})
				}
			})
			if btn.Clicked() {
				m.ws.Appearance.Tab = tb.idx
				if tb.idx == 1 {
					m.ensureSystemFontsLoaded(false)
				}
			}
		}
	})
	ui.Box(c).Height(1).FillWidth().Background(p.Divider)

	switch m.ws.Appearance.Tab {
	case 0:
		m.renderTerminalThemeTab(c, p, catalog)
	case 1:
		m.renderTerminalTypographyTab(c, p)
	default:
		m.renderTerminalInteractionTab(c, p)
	}
}

func (m *Module) renderTerminalLivePreviewBox(c *ui.Context, p uikit.Palette) {
	cfg := m.cfg()
	lightTh, darkTh := m.resolveTerminalThemes()
	th := lightTh
	if p.Dark || (cfg.Terminal.ThemeMode == "dual" && m.ws.Appearance.DualSlot == "dark") {
		th = darkTh
	}
	if cfg.Terminal.ThemeMode == "dual" && m.ws.Appearance.DualSlot == "light" {
		th = lightTh
	}
	font := m.resolveTerminalFont()
	previewSz := font.Size
	if previewSz > 16 {
		previewSz = 16
	}
	if previewSz < 11 {
		previewSz = 11
	}

	cursorCol := th.Cursor
	if cursorCol.A == 0 {
		cursorCol = th.Foreground
	}

	ui.Column(c).Shrink(0).Padding(10, 14).Gap(6).Background(p.SurfaceSub).Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Radius(9).Gap(3).Direction(ui.LeftToRight).
			Background(th.Background).Border(1, p.BorderStrong).Clip().Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "ssx@win").Font(font.Family).FontSize(previewSz).FontWeight(font.Weight).TextColor(th.Palette[2]).SingleLine()
				ui.Text(c, "~/agent_deck").Font(font.Family).FontSize(previewSz).FontWeight(font.Weight).TextColor(th.Palette[4]).SingleLine()
				ui.Text(c, "$ claude --resume 7f8e9a12").Font(font.Family).FontSize(previewSz).FontWeight(font.Weight).TextColor(th.Foreground).SingleLine()
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "✓").Font(font.Family).FontSize(previewSz).FontWeight(700).TextColor(th.Palette[10]).SingleLine()
				ui.Text(c, i18n.T("t_terminal_appearance_preview_sample")).Font(font.Family).FontSize(previewSz).FontWeight(font.Weight).TextColor(th.Foreground).SingleLine()
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "WARN").Font(font.Family).FontSize(previewSz).FontWeight(700).TextColor(th.Palette[3]).SingleLine()
				ui.Text(c, "ERR").Font(font.Family).FontSize(previewSz).FontWeight(700).TextColor(th.Palette[1]).SingleLine()
				ui.Text(c, "INFO").Font(font.Family).FontSize(previewSz).FontWeight(700).TextColor(th.Palette[6]).SingleLine()
				ui.Text(c, "PS>").Font(font.Family).FontSize(previewSz).FontWeight(font.Weight).TextColor(th.Palette[5]).SingleLine()
				switch cfg.Terminal.CursorStyle {
				case "block":
					ui.Box(c).Size(7, 13).Radius(1).Background(cursorCol)
				case "underline":
					ui.Box(c).Size(8, 2.5).Radius(1).Background(cursorCol)
				default:
					ui.Box(c).Size(2, 13).Radius(1).Background(cursorCol)
				}
			})
			ui.Row(c).Padding(4, 0, 0, 0).Gap(3).Children(func() {
				for i := range 16 {
					ui.Box(c).Grow(1).Height(5).Radius(2).Background(th.Palette[i])
				}
			})
		})
	})
}

func (m *Module) renderTerminalThemeTab(c *ui.Context, p uikit.Palette, catalog []terminalThemeCatalogItem) {
	cfg := m.cfg()
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).Unselectable().Padding(10, 14, 8, 14).Gap(8).Shrink(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_terminal_appearance_theme_mode")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for _, tm := range []struct {
						id    string
						label string
					}{
						{"auto", i18n.T("t_terminal_theme_mode_auto")},
						{"single", i18n.T("t_terminal_theme_mode_single")},
						{"dual", i18n.T("t_terminal_theme_mode_dual")},
					} {
						active := cfg.Terminal.ThemeMode == tm.id
						if uikit.RenderToggleChip(c, p, "tmode-"+tm.id, tm.label, active) {
							modeID := tm.id
							m.updateCfg(func(ac *appcfg.Config) {
								ac.Terminal.ThemeMode = modeID
								if modeID == "auto" {
									ac.Terminal.ThemePreset = "auto"
								}
							})
							m.ApplyTerminalThemeToAll()
							m.saveConfigAsync()
						}
					}
				})
			})

			if cfg.Terminal.ThemeMode == "dual" {
				ui.Row(c).Padding(6, 8).Radius(8).Gap(8).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_terminal_appearance_picking_slot")).FontSize(11).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
					if uikit.RenderToggleChip(c, p, "tslot-light", i18n.Tf("t_terminal_appearance_slot_light", i18n.Args{"name": shortThemeName(cfg.Terminal.LightThemePreset)}), m.ws.Appearance.DualSlot == "light") {
						m.ws.Appearance.DualSlot = "light"
					}
					if uikit.RenderToggleChip(c, p, "tslot-dark", i18n.Tf("t_terminal_appearance_slot_dark", i18n.Args{"name": shortThemeName(cfg.Terminal.DarkThemePreset)}), m.ws.Appearance.DualSlot != "light") {
						m.ws.Appearance.DualSlot = "dark"
					}
				})
			}

			ui.Row(c).Gap(6).Wrap().Children(func() {
				if uikit.RenderPillButton(c, p, "imp-wt-schemes", uikit.IconDownload, i18n.T("t_terminal_appearance_import_wt_btn"), false) {
					m.ImportSchemesFromLocalWT()
				}
				if uikit.RenderPillButton(c, p, "imp-file-schemes", uikit.IconUpload, i18n.T("t_terminal_appearance_import_file_btn"), false) {
					m.OpenImportSchemesFileDialog()
				}
				if uikit.RenderPillButton(c, p, "imp-paste-schemes", uikit.IconCode, i18n.T("t_terminal_appearance_import_paste_btn"), false) {
					m.ws.Appearance.ImportModalOpen = true
					m.ws.Appearance.ImportErr = ""
				}
			})

			ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(6).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(12.5, 12.5).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("tapp-theme-search"), &m.ws.Appearance.ThemeSearch).
					Grow(1).MinWidth(0).FontSize(12).TextColor(p.Text).
					Placeholder(i18n.T("t_terminal_appearance_theme_search_placeholder")).Label(i18n.T("t_terminal_appearance_theme_search_label"))
				if m.ws.Appearance.ThemeSearch != "" {
					clr := ui.ButtonBase(c.Key("tapp-theme-search-clr")).Size(16, 16).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_clear"))
					clr.Children(func() { ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted) })
					if clr.Clicked() {
						m.ws.Appearance.ThemeSearch = ""
					}
				}
			})

			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for _, f := range []struct {
					id    string
					label string
				}{
					{"all", i18n.T("t_terminal_appearance_filter_all")},
					{"featured", i18n.T("t_terminal_appearance_filter_featured")},
					{"custom", i18n.Tf("t_terminal_appearance_filter_custom", i18n.Args{"count": len(m.ws.CustomSchemes)})},
					{"dark", i18n.T("t_terminal_appearance_tone_dark")},
					{"light", i18n.T("t_terminal_appearance_tone_light")},
				} {
					if uikit.RenderToggleChip(c, p, "tf-"+f.id, f.label, m.ws.Appearance.ThemeFilter == f.id) {
						m.ws.Appearance.ThemeFilter = f.id
					}
				}
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		filtered := m.filteredTerminalThemeCatalog(catalog)
		if len(filtered) == 0 {
			ui.Column(c).Grow(1).Center().Gap(6).Padding(24).Children(func() {
				ui.Icon(c, uikit.IconPalette).Size(24, 24).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_terminal_appearance_no_matching_themes")).FontSize(12.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
				if m.ws.Appearance.ThemeFilter == "custom" {
					ui.Text(c, i18n.T("t_terminal_appearance_no_custom_themes_hint")).FontSize(11).TextColor(p.TextMuted)
				}
			})
			return
		}

		var deleteID string
		ui.List(c.Key("tapp-theme-list"), &m.ws.Appearance.ThemeListState, len(filtered), func(i int) {
			it := filtered[i]
			selected := m.isThemeCatalogItemSelected(it)
			displayName := terminalThemeDisplayName(it)

			row := ui.ButtonBase(c.Key("thcard-"+it.ID)).FillWidth().Padding(8, 10).Radius(8).
				Justify(ui.Start).AlignItems(ui.Center).Gap(9).Cursor(ui.CursorPointer).Label(displayName)
			if selected {
				row.Background(p.CardSelected).Border(1, p.AccentBorder)
			} else if row.Hovered() {
				row.Background(p.CardHover).Border(1, p.BorderStrong)
			} else {
				row.Background(p.Card).Border(1, p.Border)
			}

			row.Children(func() {
				ui.Row(c).Size(40, 28).Radius(6).Direction(ui.LeftToRight).Background(it.Background).Border(1, p.BorderStrong).
					Center().Gap(2).Shrink(0).Children(func() {
					ui.Text(c, "Aa").FontSize(11).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(it.Foreground).SingleLine()
					ui.Box(c).Size(2, 10).Radius(1).Background(it.Cursor)
				})

				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, displayName).FontSize(12).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
						if selected {
							ui.Icon(c, uikit.IconCheck).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
						}
					})
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						tone := i18n.T("t_terminal_appearance_tone_light")
						if it.IsDark {
							tone = i18n.T("t_terminal_appearance_tone_dark")
						}
						src := i18n.T("t_terminal_appearance_src_ghostty_builtin")
						if it.Source == "builtin" {
							src = i18n.T("t_terminal_appearance_src_eyecare_builtin")
						} else if it.Custom != nil {
							src = i18n.Tf("t_terminal_appearance_src_imported", i18n.Args{"source": terminalSchemeSourceLabel(it.Source)})
						}
						ui.Text(c, src+" · "+tone).FontSize(10).TextColor(p.TextMuted).SingleLine()
					})
				})

				ui.Row(c).Gap(2).Shrink(0).Children(func() {
					for _, sw := range it.Swatches {
						ui.Box(c).Size(8, 16).Radius(2).Background(sw)
					}
				})

				if it.Custom != nil {
					delBtn := ui.ButtonBase(c.Key("thdel-"+it.ID)).Size(22, 22).Radius(5).Center().
						Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_appearance_delete_imported_tip"))
					if delBtn.Hovered() {
						delBtn.Background(p.DangerSoft)
					}
					delBtn.Children(func() {
						ic := p.TextMuted
						if delBtn.Hovered() {
							ic = p.Danger
						}
						ui.Icon(c, uikit.IconTrash).Size(11.5, 11.5).TextColor(ic)
					})
					if delBtn.Clicked() {
						deleteID = it.ID
					}
				}
			})

			if row.Clicked() && deleteID == "" {
				m.ApplyTerminalThemeSelection(it.ID)
			}

			row.ContextMenu(func(menu *ui.Menu) {
				if menu.Item(i18n.T("t_terminal_appearance_menu_set_single")).Chosen() {
					m.updateCfg(func(ac *appcfg.Config) {
						ac.Terminal.ThemeMode = "single"
						ac.Terminal.ThemePreset = it.ID
					})
					m.ApplyTerminalThemeToAll()
					m.saveConfigAsync()
				}
				if menu.Item(i18n.T("t_terminal_appearance_menu_set_light")).Chosen() {
					m.updateCfg(func(ac *appcfg.Config) {
						ac.Terminal.ThemeMode = "dual"
						ac.Terminal.LightThemePreset = it.ID
					})
					m.ApplyTerminalThemeToAll()
					m.saveConfigAsync()
				}
				if menu.Item(i18n.T("t_terminal_appearance_menu_set_dark")).Chosen() {
					m.updateCfg(func(ac *appcfg.Config) {
						ac.Terminal.ThemeMode = "dual"
						ac.Terminal.DarkThemePreset = it.ID
					})
					m.ApplyTerminalThemeToAll()
					m.saveConfigAsync()
				}
				menu.Separator()
				if menu.Item(i18n.T("t_terminal_appearance_menu_copy_ghostty")).Chosen() {
					sc := m.catalogItemToColorScheme(it)
					m.copyToClipboard(c, termkit.ExportGhosttyFormat(sc))
					m.toast(i18n.T("t_terminal_toast_copied_ghostty"), displayName, "info")
				}
				if menu.Item(i18n.T("t_terminal_appearance_menu_copy_wt")).Chosen() {
					sc := m.catalogItemToColorScheme(it)
					m.copyToClipboard(c, termkit.ExportWindowsTerminalJSON(sc))
					m.toast(i18n.T("t_terminal_toast_copied_wt_json"), displayName, "info")
				}
				if it.Custom != nil {
					menu.Separator()
					if menu.Item(i18n.T("t_terminal_appearance_menu_delete_custom")).Chosen() {
						deleteID = it.ID
					}
				}
			})
		}).Grow(1).MinHeight(0).Padding(8, 12).Gap(5)

		if deleteID != "" {
			m.DeleteCustomTerminalScheme(deleteID)
		}
	})
}

func (m *Module) catalogItemToColorScheme(it terminalThemeCatalogItem) termkit.ColorScheme {
	if it.Custom != nil {
		return *it.Custom
	}
	th := m.resolveSingleTerminalTheme(it.ID, it.IsDark)
	return terminalThemeToColorScheme(it.ID, it.Name, it.Source, th)
}

func (m *Module) isThemeCatalogItemSelected(it terminalThemeCatalogItem) bool {
	cfg := m.cfg()
	switch cfg.Terminal.ThemeMode {
	case "dual":
		if m.ws.Appearance.DualSlot == "light" {
			if strings.EqualFold(cfg.Terminal.LightThemePreset, "auto") {
				return it.ID == "auto:light"
			}
			return strings.EqualFold(cfg.Terminal.LightThemePreset, it.ID)
		}
		return strings.EqualFold(cfg.Terminal.DarkThemePreset, it.ID)
	case "single":
		return strings.EqualFold(cfg.Terminal.ThemePreset, it.ID)
	default:
		return it.ID == "auto" || it.ID == "auto:light"
	}
}

func (m *Module) filteredTerminalThemeCatalog(catalog []terminalThemeCatalogItem) []terminalThemeCatalogItem {
	q := strings.ToLower(strings.TrimSpace(m.ws.Appearance.ThemeSearch))
	filter := m.ws.Appearance.ThemeFilter
	if filter == "" {
		filter = "all"
	}
	out := make([]terminalThemeCatalogItem, 0, len(catalog))
	for _, it := range catalog {
		switch filter {
		case "featured":
			if !it.Featured {
				continue
			}
		case "custom":
			if it.Custom == nil {
				continue
			}
		case "dark":
			if !it.IsDark {
				continue
			}
		case "light":
			if it.IsDark {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(terminalThemeDisplayName(it) + " " + it.Name + " " + it.Source + " " + terminalSchemeSourceLabel(it.Source))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

func (m *Module) renderTerminalTypographyTab(c *ui.Context, p uikit.Palette) {
	m.ensureSystemFontsLoaded(false)
	labelW := m.kvLabelWidth(56, 86)
	cfg := m.cfg()

	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).Unselectable().Padding(10, 14, 8, 14).Gap(8).Shrink(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_size")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				if uikit.RenderPillButton(c, p, "tapp-fs-dec", nil, "-0.5", false) && cfg.Terminal.FontSize > 10 {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontSize -= 0.5 })
					m.ApplyTerminalFontToAll()
					m.saveConfigAsync()
				}
				ui.Textf(c, "%.1f", cfg.Terminal.FontSize).FontSize(12).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text)
				if uikit.RenderPillButton(c, p, "tapp-fs-inc", nil, "+0.5", false) && cfg.Terminal.FontSize < 24 {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontSize += 0.5 })
					m.ApplyTerminalFontToAll()
					m.saveConfigAsync()
				}
				if uikit.RenderPillButton(c, p, "tapp-fs-reset", nil, "13.5", false) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontSize = 13.5 })
					m.ApplyTerminalFontToAll()
					m.saveConfigAsync()
				}
				ui.Spacer(c)
				ui.Text(c, i18n.T("t_terminal_font_ligatures")).FontSize(11.5).TextColor(p.TextSecondary)
				ligOn := !cfg.Terminal.DisableLigatures
				if ui.Switch(c.Key("tapp-ligatures"), &ligOn).Label(i18n.T("t_terminal_font_ligatures_label")).Changed() {
					disable := !ligOn
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableLigatures = disable })
					m.ApplyTerminalFontToAll()
					m.saveConfigAsync()
				}
			})

			ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_weight")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				for _, w := range []struct {
					val   int
					label string
				}{
					{300, i18n.T("t_terminal_font_weight_300")},
					{400, i18n.T("t_terminal_font_weight_400")},
					{500, i18n.T("t_terminal_font_weight_500")},
					{600, i18n.T("t_terminal_font_weight_600")},
					{700, i18n.T("t_terminal_font_weight_700")},
				} {
					if uikit.RenderToggleChip(c, p, fmt.Sprintf("tw-%d", w.val), w.label, cfg.Terminal.FontWeight == w.val) {
						val := w.val
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontWeight = val })
						m.ApplyTerminalFontToAll()
						m.saveConfigAsync()
					}
				}
			})

			ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_line_height")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				for _, lh := range []float32{1.00, 1.10, 1.15, 1.25, 1.35, 1.50} {
					active := absFloat32(cfg.Terminal.LineHeight-lh) < 0.02
					if uikit.RenderToggleChip(c, p, fmt.Sprintf("tlh-%.2f", lh), fmt.Sprintf("%.2fx", lh), active) {
						val := lh
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.LineHeight = val })
						m.ApplyTerminalFontToAll()
						m.saveConfigAsync()
					}
				}
			})

			ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_cell_width")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				for _, cw := range []struct {
					val   float32
					label string
				}{
					{0.95, i18n.T("t_terminal_font_cell_compact")},
					{1.00, i18n.T("t_terminal_font_cell_standard")},
					{1.05, i18n.T("t_terminal_font_cell_relaxed")},
					{1.10, i18n.T("t_terminal_font_cell_wide")},
				} {
					active := absFloat32(cfg.Terminal.CellWidth-cw.val) < 0.02
					if uikit.RenderToggleChip(c, p, fmt.Sprintf("tcw-%.2f", cw.val), cw.label, active) {
						val := cw.val
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CellWidth = val })
						m.ApplyTerminalFontToAll()
						m.saveConfigAsync()
					}
				}
			})

			ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_contrast")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				for _, mc := range []struct {
					val   float32
					label string
				}{
					{1.0, i18n.T("t_terminal_font_contrast_off")},
					{2.5, i18n.T("t_terminal_font_contrast_soft")},
					{3.5, i18n.T("t_terminal_font_contrast_eyecare")},
					{4.5, i18n.T("t_terminal_font_contrast_high")},
					{7.0, i18n.T("t_terminal_font_contrast_max")},
				} {
					active := absFloat32(cfg.Terminal.MinimumContrast-mc.val) < 0.2
					if uikit.RenderToggleChip(c, p, fmt.Sprintf("tmc-%.1f", mc.val), mc.label, active) {
						val := mc.val
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.MinimumContrast = val })
						m.ApplyTerminalInteractionToAll()
						m.saveConfigAsync()
					}
				}
			})

			fbVal := cfg.Terminal.FallbackFonts
			featVal := cfg.Terminal.FontFeatures
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_fallback_stack")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				ui.Row(c).Grow(1).Height(28).Padding(0, 8).Radius(7).Direction(ui.LeftToRight).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("tapp-fallback-fonts"), &fbVal).
						Grow(1).MinWidth(0).FontSize(11.5).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
						Placeholder("Cascadia Code, Consolas, Microsoft YaHei UI, monospace").Label(i18n.T("t_terminal_font_fallback_label"))
				})
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_ot_features")).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Width(labelW).Shrink(0)
				ui.Row(c).Grow(1).Height(28).Padding(0, 8).Radius(7).Direction(ui.LeftToRight).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("tapp-font-feat"), &featVal).
						Grow(1).MinWidth(0).FontSize(11.5).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
						Placeholder(i18n.T("t_terminal_font_ot_placeholder")).Label(i18n.T("t_terminal_font_ot_label"))
				})
			})
			if fbVal != cfg.Terminal.FallbackFonts || featVal != cfg.Terminal.FontFeatures {
				fb, feat := fbVal, featVal
				m.updateCfg(func(ac *appcfg.Config) {
					ac.Terminal.FallbackFonts = fb
					ac.Terminal.FontFeatures = feat
				})
				m.ApplyTerminalFontToAll()
				m.saveConfigAsync()
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		ui.Column(c).Unselectable().Padding(8, 14, 6, 14).Gap(6).Shrink(0).Children(func() {
			monoCount := 0
			for _, f := range m.ws.SystemFonts {
				if f.Monospace {
					monoCount++
				}
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.Tf("t_terminal_font_system_fonts_count", i18n.Args{"count": len(m.ws.SystemFonts)})).FontSize(12).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
				if uikit.RenderToggleChip(c, p, "tfont-mono", i18n.Tf("t_terminal_font_filter_mono", i18n.Args{"count": monoCount}), m.ws.Appearance.FontOnlyMono) {
					m.ws.Appearance.FontOnlyMono = true
				}
				if uikit.RenderToggleChip(c, p, "tfont-all", i18n.Tf("t_terminal_font_filter_all", i18n.Args{"count": len(m.ws.SystemFonts)}), !m.ws.Appearance.FontOnlyMono) {
					m.ws.Appearance.FontOnlyMono = false
				}
				if m.renderCompactIconBtn(c, p, "tfont-rescan", uikit.IconRefresh, i18n.T("t_terminal_font_rescan_tip"), false) {
					m.ensureSystemFontsLoaded(true)
				}
			})

			if wtFont := strings.TrimSpace(m.ws.WTMeta.DefaultFont); wtFont != "" {
				curPrimary := termkit.PrimaryFontName(cfg.Terminal.FontFamily)
				if uikit.RenderToggleChip(c, p, "tfont-wt-pick", i18n.Tf("t_terminal_font_use_wt_default", i18n.Args{"font": wtFont}), strings.EqualFold(curPrimary, wtFont)) {
					chosen := wtFont
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontFamily = chosen })
					m.ApplyTerminalFontToAll()
					m.saveConfigAsync()
				}
			}

			ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("tapp-font-search"), &m.ws.Appearance.FontSearch).
					Grow(1).MinWidth(0).FontSize(11.5).TextColor(p.Text).
					Placeholder(i18n.T("t_terminal_font_search_placeholder")).Label(i18n.T("t_terminal_font_search_label"))
				if m.ws.Appearance.FontSearch != "" {
					clr := ui.ButtonBase(c.Key("tapp-font-search-clr")).Size(16, 16).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_clear"))
					clr.Children(func() { ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted) })
					if clr.Clicked() {
						m.ws.Appearance.FontSearch = ""
					}
				}
			})
		})

		fonts := m.filteredSystemFonts()
		if m.ws.FontsLoading && len(fonts) == 0 {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_loading")).FontSize(12).TextColor(p.TextMuted)
			})
			return
		}
		if len(fonts) == 0 {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, i18n.T("t_terminal_font_no_match")).FontSize(12).TextColor(p.TextMuted)
			})
			return
		}

		curPrimary := termkit.PrimaryFontName(cfg.Terminal.FontFamily)
		ui.List(c.Key("tapp-font-list"), &m.ws.Appearance.FontListState, len(fonts), func(i int) {
			f := fonts[i]
			selected := strings.EqualFold(curPrimary, f.Family) || (f.DisplayName != "" && strings.EqualFold(curPrimary, f.DisplayName))

			row := ui.ButtonBase(c.Key("sfont-"+f.Family)).FillWidth().Padding(7, 10).Radius(8).
				Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(f.Label())
			if selected {
				row.Background(p.CardSelected).Border(1, p.AccentBorder)
			} else if row.Hovered() {
				row.Background(p.CardHover).Border(1, p.BorderStrong)
			} else {
				row.Background(p.Card).Border(1, p.Border)
			}
			row.Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, f.Label()).FontSize(12).FontWeight(p.FW(600)).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
						if f.Monospace {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_terminal_font_badge_mono"))
						}
						if selected {
							ui.Icon(c, uikit.IconCheck).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
						}
					})
					ui.Text(c, i18n.T("t_terminal_font_preview_sample")).
						Font(termkit.ComposeFontStack(f.Family, cfg.Terminal.FallbackFonts)).
						Direction(ui.LeftToRight).
						FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
				})
			})
			if row.Clicked() {
				fam := f.Family
				m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontFamily = fam })
				m.ApplyTerminalFontToAll()
				m.saveConfigAsync()
			}
		}).Grow(1).MinHeight(0).Padding(4, 12, 10, 12).Gap(4)
	})
}

func (m *Module) filteredSystemFonts() []termkit.SystemFont {
	q := strings.TrimSpace(m.ws.Appearance.FontSearch)
	onlyMono := m.ws.Appearance.FontOnlyMono
	out := make([]termkit.SystemFont, 0, len(m.ws.SystemFonts))
	for _, f := range m.ws.SystemFonts {
		if onlyMono && !f.Monospace {
			continue
		}
		if q != "" && !f.MatchesQuery(q) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (m *Module) renderTerminalInteractionTab(c *ui.Context, p uikit.Palette) {
	cfg := m.cfg()
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Unselectable().Padding(12, 14).Gap(12).Children(func() {
			ui.Column(c).Gap(8).Padding(12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_terminal_interaction_cursor_title"), i18n.T("t_terminal_interaction_instant_hint"))
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for _, cs := range []struct {
						id    string
						label string
					}{
						{"bar", i18n.T("t_terminal_interaction_cursor_bar")},
						{"block", i18n.T("t_terminal_interaction_cursor_block")},
						{"underline", i18n.T("t_terminal_interaction_cursor_underline")},
					} {
						if uikit.RenderToggleChip(c, p, "tcur-"+cs.id, cs.label, cfg.Terminal.CursorStyle == cs.id) {
							style := cs.id
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CursorStyle = style })
							m.ApplyTerminalCursorToAll()
							m.saveConfigAsync()
						}
					}
				})
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_terminal_interaction_cursor_blink")).FontSize(12).TextColor(p.Text).Grow(1)
					blink := !cfg.Terminal.CursorNoBlink
					if ui.Switch(c.Key("tcur-blink"), &blink).Label(i18n.T("t_terminal_interaction_cursor_blink")).Changed() {
						noBlink := !blink
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CursorNoBlink = noBlink })
						m.ApplyTerminalCursorToAll()
						m.saveConfigAsync()
					}
				})
			})

			ui.Column(c).Gap(8).Padding(12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_terminal_interaction_padding_mouse_title"), "")
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_terminal_interaction_padding_label")).FontSize(12).TextColor(p.Text).Grow(1)
					for _, pp := range []struct {
						id    string
						label string
					}{
						{"compact", i18n.T("t_terminal_interaction_pad_compact")},
						{"comfortable", i18n.T("t_terminal_interaction_pad_comfortable")},
						{"spacious", i18n.T("t_terminal_interaction_pad_spacious")},
					} {
						if uikit.RenderToggleChip(c, p, "tpad-"+pp.id, pp.label, cfg.Terminal.PaddingPreset == pp.id) {
							preset := pp.id
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.PaddingPreset = preset })
							m.saveConfigAsync()
							m.toast(i18n.T("t_terminal_toast_padding_updated"), i18n.T("t_terminal_toast_padding_updated_desc"), "info")
						}
					}
				})
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_terminal_interaction_copy_on_select")).FontSize(12).TextColor(p.Text).Grow(1)
					copySel := cfg.Terminal.CopyOnSelect
					if ui.Switch(c.Key("tcopy-sel"), &copySel).Label(i18n.T("t_terminal_interaction_copy_on_select_label")).Changed() {
						val := copySel
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CopyOnSelect = val })
						m.ApplyTerminalInteractionToAll()
						m.saveConfigAsync()
					}
				})
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_termcmd_interaction_vscode_jump")).FontSize(12).TextColor(p.Text).Grow(1)
					vscodeJump := !cfg.Terminal.DisableVSCodePathJump
					if ui.Switch(c.Key("tvscode-jump"), &vscodeJump).Label(i18n.T("t_termcmd_interaction_vscode_jump_label")).Changed() {
						disable := !vscodeJump
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableVSCodePathJump = disable })
						m.saveConfigAsync()
					}
				})
				ui.Column(c).Gap(5).Children(func() {
					ui.Text(c, i18n.T("t_terminal_interaction_right_click_title")).FontSize(11.5).TextColor(p.TextSecondary)
					ui.Row(c).Gap(6).Wrap().Children(func() {
						for _, rc := range []struct {
							id    string
							label string
						}{
							{"menu", i18n.T("t_terminal_interaction_rc_menu")},
							{"copy_or_paste", i18n.T("t_terminal_interaction_rc_copy_or_paste")},
							{"paste", i18n.T("t_terminal_interaction_rc_paste")},
						} {
							if uikit.RenderToggleChip(c, p, "trc-"+rc.id, rc.label, cfg.Terminal.RightClickAction == rc.id) {
								action := rc.id
								m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.RightClickAction = action })
								m.saveConfigAsync()
							}
						}
					})
				})
			})

			ui.Column(c).Gap(8).Padding(12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_term_alert_cfg_section"), i18n.T("t_term_alert_cfg_section_hint"))
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_term_alert_cfg_enable")).FontSize(12).TextColor(p.Text).Grow(1)
					bellOn := cfg.Terminal.BellNotifyEnabled()
					if ui.Switch(c.Key("talert-enable"), &bellOn).Label(i18n.T("t_term_alert_cfg_enable")).Changed() {
						disable := !bellOn
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableBellNotify = disable })
						m.saveConfigAsync()
					}
				})
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_term_alert_cfg_sound")).FontSize(12).TextColor(p.Text).Grow(1)
					if uikit.RenderPillButton(c, p, "talert-sound-test", uikit.IconBell, i18n.T("t_term_alert_cfg_sound_test"), false) {
						m.PlayTerminalChimePreview()
					}
					soundOn := cfg.Terminal.NotifySoundEnabled()
					if ui.Switch(c.Key("talert-sound"), &soundOn).Label(i18n.T("t_term_alert_cfg_sound")).Changed() {
						disable := !soundOn
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableNotifySound = disable })
						m.saveConfigAsync()
					}
				})
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_term_alert_cfg_desktop")).FontSize(12).TextColor(p.Text).Grow(1)
					desktopOn := cfg.NotifyDesktop
					if ui.Switch(c.Key("talert-desktop"), &desktopOn).Label(i18n.T("t_term_alert_cfg_desktop")).Changed() {
						val := desktopOn
						m.updateCfg(func(ac *appcfg.Config) { ac.NotifyDesktop = val })
						m.saveConfigAsync()
					}
				})
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_term_alert_cfg_idle_fallback")).FontSize(11.5).TextColor(p.TextSecondary).Grow(1)
					idleOn := cfg.Terminal.IdleAttentionFallback
					if ui.Switch(c.Key("talert-idle"), &idleOn).Label(i18n.T("t_term_alert_cfg_idle_fallback")).Changed() {
						val := idleOn
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.IdleAttentionFallback = val })
						m.saveConfigAsync()
					}
				})
			})

			ui.Column(c).Gap(8).Padding(12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_terminal_interaction_wt_sync_title"), i18n.Tn("t_terminal_interaction_wt_synced_profiles", len(m.ws.Profiles), nil))
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_terminal_interaction_wt_reuse_window")).FontSize(12).TextColor(p.Text).Grow(1)
					reuseWT := cfg.Terminal.ReuseWTWindow
					if ui.Switch(c.Key("tapp-wt-reuse"), &reuseWT).Label(i18n.T("t_terminal_interaction_wt_reuse_window_label")).Changed() {
						val := reuseWT
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ReuseWTWindow = val })
						m.saveConfigAsync()
					}
				})
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if uikit.RenderPillButton(c, p, "tapp-rescan-wt", uikit.IconRefresh, i18n.T("t_terminal_interaction_rescan_wt_btn"), false) {
						m.refreshTerminalProfiles()
						m.toast(i18n.T("t_terminal_toast_wt_resynced"), i18n.Tn("t_terminal_toast_wt_profiles_found", len(m.ws.Profiles), nil), "success")
					}
					if uikit.RenderPillButton(c, p, "tapp-imp-wt", uikit.IconDownload, i18n.T("t_terminal_interaction_import_wt_btn"), false) {
						m.ImportSchemesFromLocalWT()
					}
				})
			})
		})
	})
}

func (m *Module) renderTerminalImportModal(c *ui.Context, p uikit.Palette) {
	if !m.ws.Appearance.ImportModalOpen {
		return
	}
	winW, _ := c.Size()
	modalW := m.kvLabelWidth(560, 592)
	if winW > 0 && winW-32 < modalW {
		modalW = max(float32(340), winW-32)
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("term-import-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(36).Children(func() {
			back := ui.Box(c.Key("term-import-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.ws.Appearance.ImportModalOpen = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				card := ui.Column(c.Key("term-import-card")).Width(modalW).MaxHeight(620).Radius(13).
					Background(p.Drawer).Border(1, p.BorderStrong).Shadow(0, 16, 40, 0, p.ShadowDrawer).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_terminal_import_modal_title")).Transition(uikit.ModalMotion)

				card.Children(func() {
					ui.Row(c).Height(44).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconPalette).Size(15, 15).TextColor(p.Accent)
						ui.Text(c, i18n.T("t_terminal_import_modal_title")).FontSize(13.5).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "close-timp", uikit.IconClose, i18n.T("t_terminal_action_close"), false) {
							m.ws.Appearance.ImportModalOpen = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, i18n.T("t_terminal_import_modal_formats_hint")).
							FontSize(11).TextColor(p.TextSecondary)

						uikit.RenderFieldLabel(c, p, i18n.T("t_terminal_import_modal_name_label"), i18n.T("t_terminal_import_modal_name_hint"))
						uikit.RenderStyledInput(c, p, "timp-name", &m.ws.Appearance.ImportNameDraft, i18n.T("t_terminal_import_modal_name_placeholder"), i18n.T("t_terminal_import_modal_name_a11y"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_terminal_import_modal_raw_label"), i18n.T("t_terminal_import_modal_raw_hint"))
						ui.Box(c).FillWidth().Height(210).Padding(8, 10).Radius(8).Direction(ui.LeftToRight).
							Background(p.Input).Border(1, p.Border).Clip().Children(func() {
							ui.TextAreaBase(c.Key("timp-text"), &m.ws.Appearance.ImportTextDraft).
								Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).FontSize(11.5).TextColor(p.Text).
								Placeholder(i18n.T("t_terminal_import_modal_raw_placeholder")).
								Label(i18n.T("t_terminal_import_modal_raw_label"))
						})

						if m.ws.Appearance.ImportErr != "" {
							ui.Text(c, m.ws.Appearance.ImportErr).FontSize(11.5).TextColor(p.Danger)
						}

						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							if uikit.RenderPillButton(c, p, "timp-file", uikit.IconUpload, i18n.T("t_terminal_import_modal_pick_file"), false) {
								m.ws.Appearance.ImportModalOpen = false
								m.OpenImportSchemesFileDialog()
							}
							if uikit.RenderPillButton(c, p, "timp-clip", uikit.IconCopy, i18n.T("t_terminal_import_modal_from_clipboard"), false) {
								if clip := strings.TrimSpace(c.ReadClipboard()); clip != "" {
									m.ws.Appearance.ImportTextDraft = clip
									m.ws.Appearance.ImportErr = ""
								}
							}
							ui.Spacer(c)
							if uikit.RenderPillButton(c, p, "timp-cancel", nil, i18n.T("t_terminal_action_cancel"), false) {
								m.ws.Appearance.ImportModalOpen = false
							}
							if uikit.RenderPrimaryAction(c, p, "timp-ok", uikit.IconCheck, i18n.T("t_terminal_import_modal_submit")) {
								if err := m.ImportSchemesFromText(m.ws.Appearance.ImportTextDraft, m.ws.Appearance.ImportNameDraft); err != nil {
									m.ws.Appearance.ImportErr = i18n.FormatError(err)
								} else {
									m.ws.Appearance.ImportModalOpen = false
									m.ws.Appearance.ImportNameDraft = ""
									m.ws.Appearance.ImportTextDraft = ""
									m.ws.Appearance.ImportErr = ""
								}
							}
						})
					})
				})
			})
		})
	})
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
