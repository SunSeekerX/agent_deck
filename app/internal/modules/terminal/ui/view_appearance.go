package ui

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderTerminalAppearanceDrawer 渲染滑出式「终端外观与配色中心」抽屉（600+ 主题库 + 多终端导入 + 全量系统字体与排版精调）
func (m *Module) renderTerminalAppearanceDrawer(p uikit.Palette) {
	ui.Show(func() bool {
		m.appearRev.Track()
		return m.ws.Appearance.Open
	}, func() {
		c := ui.Current()
		topOffset := max(c.TitleBar().Peek().Bottom, topBarHeight) + 8
		winW := c.Size().Peek().Width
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
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("term-appearance", uikit.DialogMaskLockOptions{
				Locked: func() bool {
					m.appearRev.Track()
					return m.ws.Appearance.KeybindFormOpen || m.ws.Appearance.KeybindCapturing
				},
				Busy: func() bool {
					m.appearRev.Track()
					return m.ws.Appearance.KeybindCapturing
				},
				OnClose: uikit.BatchAction(func() {
					m.ws.Appearance.Open = false
				}, &m.appearRev, &m.mainRev),
			})
			back := ui.Box().Key("term-appearance-backdrop").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(23), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 23)

			panel := ui.Column().Key("term-appearance-panel").Selectable().Style(s.Position(s.Absolute), s.Top(topOffset), s.InsetEnd(10), s.Bottom(func() float32 {
				m.appearRev.Track()
				if m.ws.Appearance.KeybindFormOpen || m.ws.Appearance.KeybindCapturing {
					return uikit.DialogMaskHintReserve
				}
				return 10
			}), s.Width(panelW), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Overflow(s.Clip), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.InnerGlow, Inset: true}, s.BoxShadow{X: shadowX, Y: 12, Blur: 32, Spread: 0, Color: p.ShadowDrawer}), s.ZIndex(24), motion).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_terminal_appearance_title"))
			mask.BindPanel(panel)

				panel.Children(func() {
					ui.Row().Unselectable().Style(s.Height(topBarHeight), s.NoShrink(true), s.Padding(0, 14, 0, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconPalette).Style(uikit.SizeAttr(15.5, 15.5), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(i18n.T("t_terminal_appearance_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
							ui.Text(func() string {
								m.appearRev.Track()
								cfg := m.cfg()
								return fmt.Sprintf("%s · %s %.1f", m.currentThemeLabel(), termkit.PrimaryFontName(cfg.Terminal.FontFamily), cfg.Terminal.FontSize)
							}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
						})
						uikit.RenderIconButton(p, "close-term-app", uikit.IconClose, i18n.T("t_terminal_action_close_esc"), false, func() {
							m.ws.Appearance.Open = false
							m.bumpAppear()
							m.bumpMain()
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					m.RenderAppearanceBody(p)
				})
			})
	})
}

// RenderAppearanceBody 渲染可复用的终端外观主体（抽屉全高布局：实时预览 + 主题/字体/交互三页签与虚拟滚动列表）。
func (m *Module) RenderAppearanceBody(p uikit.Palette) {
	m.renderAppearanceContent(p, false, "tapp")
}

// RenderAppearanceFullHeight 在偏好设置「终端」独立页签中全高铺满底部可用空间（零空白、零双重滚动条）。
func (m *Module) RenderAppearanceFullHeight(p uikit.Palette) {
	m.renderAppearanceContent(p, false, "tapp-page")
}

// RenderAppearanceInline 在偏好设置抽屉或搜索结果中原地内嵌完整终端外观配置（实时预览 + 四态明暗 + 600+ 配色/字体/交互）。
func (m *Module) RenderAppearanceInline(p uikit.Palette) {
	m.renderAppearanceContent(p, true, "tapp-in")
}

func (m *Module) renderAppearanceContent(p uikit.Palette, inline bool, kp string) {
	m.ensureTerminalAppearanceReady()

	m.renderTerminalLivePreviewBox(p)

	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

	ui.Row().Unselectable().Style(s.Height(38), s.NoShrink(true), s.Padding(0, 14), s.Gap(6), s.Background(p.Card), s.Align(s.Center)).Children(func() {
		tabs := []struct {
			idx     int
			label   string
			badgeFn func() string
		}{
			{0, i18n.T("t_terminal_appearance_tab_themes"), func() string {
				m.appearRev.Track()
				n := len(m.ensureThemeCatalogBuilt())
				if n == 0 {
					return ""
				}
				return fmt.Sprintf("%d", n)
			}},
			{1, i18n.T("t_terminal_appearance_tab_fonts"), func() string {
				m.appearRev.Track()
				n := len(m.ws.SystemFonts)
				if n == 0 {
					return ""
				}
				return fmt.Sprintf("%d", n)
			}},
			{2, i18n.T("t_terminal_appearance_tab_interaction"), nil},
		}

		for _, tb := range tabs {
			tabIdx := tb.idx
			badgeFn := tb.badgeFn
			isAct := func() bool {
				m.appearRev.Track()
				return m.ws.Appearance.Tab == tabIdx
			}
			hovered := ui.NewSignal(false)
			btn := ui.ButtonBase().Key(fmt.Sprintf("%s-tab-%d", kp, tabIdx)).Style(
				s.Height(28), s.Padding(0, 10), s.Radius(7), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
				s.BorderWidth(1),
				s.Background(func() s.Color {
					if isAct() {
						return p.AccentSoft
					}
					if hovered.Get() {
						return p.SurfaceSub
					}
					return s.Transparent
				}),
				s.BorderColor(func() s.Color {
					if isAct() {
						return p.AccentBorder
					}
					return s.Transparent
				}),
			).Label(tb.label)
			btn.OnHover(func(in bool) { hovered.Set(in) })
			fgFn := func() s.Color {
				if isAct() {
					return p.Accent
				}
				return p.TextSecondary
			}
			btn.Children(func() {
				ui.Text(tb.label).Style(
					s.FontSize(p.FS(12)),
					s.FontWeight(func() s.Weight {
						if isAct() {
							return s.Weight(p.FW(600))
						}
						return s.Weight(p.FW(500))
					}),
					s.TextColor(fgFn),
					s.SingleLine(true),
				)
				if badgeFn != nil {
					ui.Show(func() bool { return badgeFn() != "" }, func() {
						ui.Box().Style(s.Padding(0, 5), s.Radius(99), s.Background(p.SurfaceSub)).Children(func() {
							ui.Text(badgeFn).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(fgFn), s.SingleLine(true))
						})
					})
				}
			})
			btn.OnClick(m.appearRev.Action(func() {
				m.ws.Appearance.Tab = tabIdx
				if tabIdx == 1 {
					m.ensureSystemFontsLoaded(false)
				}
			}))
		}
	})

	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

	ui.DynamicOn(func() int {
		m.appearRev.Track()
		return m.ws.Appearance.Tab
	}, func(tab int) {
		switch tab {
		case 0:
			m.renderTerminalThemeTab(p, inline, kp)
		case 1:
			m.renderTerminalTypographyTab(p, inline, kp)
		default:
			m.renderTerminalInteractionTab(p, inline, kp)
		}
	})
}

func (m *Module) renderTerminalLivePreviewBox(p uikit.Palette) {
	pickPreview := func() (appcfg.Config, s.Color, s.Color, s.Color, [16]s.Color) {
		cfg := m.cfg()
		lightTh, darkTh := m.resolveTerminalThemes()
		th := lightTh
		switch cfg.Terminal.NormalizedThemeMode() {
		case "dark":
			th = darkTh
		case "light":
			th = lightTh
		case "dual":
			if m.ws.Appearance.DualSlot == "light" {
				th = lightTh
			} else {
				th = darkTh
			}
		default:
			if p.Dark {
				th = darkTh
			}
		}
		cursorCol := th.Cursor
		if cursorCol.A == 0 {
			cursorCol = th.Foreground
		}
		return cfg, th.Background, th.Foreground, cursorCol, th.Palette
	}

	type livePreviewKey struct {
		hasTerm        bool
		shader         string
		scrollbarMode  string
		scrollbarWidth int
		scrollbarStyle string
		scrollbarTrack string
		fg             s.Color
		dark           bool
	}

	ui.Column().Style(s.NoShrink(true), s.Padding(10, 14), s.Gap(6), s.Background(p.SurfaceSub)).Children(func() {
		ui.DynamicOn(func() livePreviewKey {
			m.appearRev.Track()
			cfg, _, fg, _, _ := pickPreview()
			liveTerm := m.ensureAppearancePreviewTerminal()
			return livePreviewKey{
				hasTerm:        liveTerm != nil,
				shader:         cfg.Terminal.NormalizedShaderPreset(),
				scrollbarMode:  cfg.Terminal.NormalizedScrollbarMode(),
				scrollbarWidth: cfg.Terminal.EffectiveScrollbarWidth(),
				scrollbarStyle: cfg.Terminal.NormalizedScrollbarStyle(),
				scrollbarTrack: cfg.Terminal.NormalizedScrollbarTrack(),
				fg:             fg,
				dark:           p.Dark,
			}
		}, func(k livePreviewKey) {
			if k.hasTerm {
				liveTerm := m.ensureAppearancePreviewTerminal()
				if liveTerm != nil {
					cfg, _, fg, _, _ := pickPreview()
					ui.Column().Key("tapp-live-vt-wrap").Style(
						s.Width(s.Fill), s.Radius(9),
						s.Background(func() s.Color {
							m.appearRev.Track()
							_, bg, _, _, _ := pickPreview()
							return bg
						}),
						s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Overflow(s.Clip),
					).Children(func() {
						ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Align(s.Center), s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(i18n.T("t_term_cfg_live_preview_vt")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
							ui.Row().Style(s.Gap(2), s.NoShrink(true)).Children(func() {
								for i := range 8 {
									idx := i
									ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(2), s.Background(func() s.Color {
										m.appearRev.Track()
										_, _, _, _, pal := pickPreview()
										return pal[idx]
									}))
								}
							})
						})
						vtBox := ui.Box().Style(s.Width(s.Fill), s.Height(112), s.Overflow(s.Clip)).Direction(ui.LeftToRight)
						if eff := uikit.TerminalShaderEffect(k.shader); eff != nil {
							vtBox.Effect(eff)
						}
						vtBox.Children(func() {
							termtheme.RenderTerminalView(
								"tapp-live-vt", liveTerm, nil,
								cfg.Terminal, fg, p.Dark,
								m.ws.Appearance.PreviewScrollbar, &m.scrollbarThemeCache, nil,
							)
						})
					})
					return
				}
			}

			type fallbackPreviewKey struct {
				bg          s.Color
				fg          s.Color
				cursorCol   s.Color
				pal         [16]s.Color
				fontFamily  string
				fontSize    float32
				fontWeight  int
				cursorStyle string
			}
			ui.DynamicOn(func() fallbackPreviewKey {
				m.appearRev.Track()
				cfg, bg, fg, cursorCol, pal := pickPreview()
				font := m.resolveTerminalFont()
				return fallbackPreviewKey{
					bg:          bg,
					fg:          fg,
					cursorCol:   cursorCol,
					pal:         pal,
					fontFamily:  font.Family,
					fontSize:    font.Size,
					fontWeight:  int(font.Weight),
					cursorStyle: cfg.Terminal.CursorStyle,
				}
			}, func(fk fallbackPreviewKey) {
				previewSz := fk.fontSize
				if previewSz > 16 {
					previewSz = 16
				}
				if previewSz < 11 {
					previewSz = 11
				}

				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(3), s.Background(fk.bg), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Overflow(s.Clip)).Direction(ui.LeftToRight).
					Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text("ssx@win").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(s.Weight(fk.fontWeight)), s.TextColor(fk.pal[2]), s.SingleLine(true))
							ui.Text("~/agent_deck").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(s.Weight(fk.fontWeight)), s.TextColor(fk.pal[4]), s.SingleLine(true))
							ui.Text("$ claude --resume 7f8e9a12").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(s.Weight(fk.fontWeight)), s.TextColor(fk.fg), s.SingleLine(true))
						})
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text("✓").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(700), s.TextColor(fk.pal[10]), s.SingleLine(true))
							ui.Text(i18n.T("t_terminal_appearance_preview_sample")).Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(s.Weight(fk.fontWeight)), s.TextColor(fk.fg), s.SingleLine(true))
						})
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text("WARN").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(700), s.TextColor(fk.pal[3]), s.SingleLine(true))
							ui.Text("ERR").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(700), s.TextColor(fk.pal[1]), s.SingleLine(true))
							ui.Text("INFO").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(700), s.TextColor(fk.pal[6]), s.SingleLine(true))
							ui.Text("PS>").Style(s.Font(fk.fontFamily), s.FontSize(previewSz), s.FontWeight(s.Weight(fk.fontWeight)), s.TextColor(fk.pal[5]), s.SingleLine(true))
							switch fk.cursorStyle {
							case "block":
								ui.Box().Style(uikit.SizeAttr(7, 13), s.Radius(1), s.Background(fk.cursorCol))
							case "underline":
								ui.Box().Style(uikit.SizeAttr(8, 2.5), s.Radius(1), s.Background(fk.cursorCol))
							default:
								ui.Box().Style(uikit.SizeAttr(2, 13), s.Radius(1), s.Background(fk.cursorCol))
							}
						})
						ui.Row().Style(s.Padding(4, 0, 0, 0), s.Gap(3)).Children(func() {
							for i := range 16 {
								ui.Box().Style(s.Grow(1), s.Height(5), s.Radius(2), s.Background(fk.pal[i]))
							}
						})
					})
			})
		})
	})
}

func (m *Module) renderTerminalThemeTab(p uikit.Palette, inline bool, kp string) {
	c := ui.Current()
	rootStyle := []s.Attr{s.Width(s.Fill)}
	if !inline {
		rootStyle = append(rootStyle, s.Grow(1), s.MinHeight(0))
	}
	themeSearchSig := uikit.BindString(&m.ws.Appearance.ThemeSearch, func(string) {
		m.bumpAppear()
	})
	ui.Column().Style(rootStyle...).Children(func() {
		ui.Column().Unselectable().Style(s.Padding(10, 14, 8, 14), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Column().Style(s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_appearance_theme_mode")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
					ui.Row().Style(s.Gap(4), s.Wrap(true)).Children(func() {
						for _, tm := range []struct {
							id    string
							label string
						}{
							{"auto", i18n.T("t_terminal_theme_mode_auto")},
							{"dark", i18n.T("t_terminal_theme_mode_dark")},
							{"light", i18n.T("t_terminal_theme_mode_light")},
							{"dual", i18n.T("t_terminal_theme_mode_dual")},
						} {
							modeID := tm.id
							lbl := tm.label
							renderToggleChipReactive(p, kp+"-tmode-"+modeID,
								func() string { return lbl },
								func() bool {
									m.appearRev.Track()
									cfg := m.cfg()
									curMode := cfg.Terminal.NormalizedThemeMode()
									if curMode == modeID {
										return true
									}
									if curMode == "single" {
										th := m.resolveSingleTerminalTheme(cfg.Terminal.ThemePreset, true)
										if th != nil && isDarkUIColor(th.Background) && modeID == "dark" {
											return true
										}
										if th != nil && !isDarkUIColor(th.Background) && modeID == "light" {
											return true
										}
									}
									return false
								},
								func() {
									m.updateCfg(func(ac *appcfg.Config) {
										ac.Terminal.ThemeMode = modeID
										switch modeID {
										case "auto":
											ac.Terminal.ThemePreset = "auto"
										case "dark":
											if strings.TrimSpace(ac.Terminal.DarkThemePreset) == "" || strings.EqualFold(strings.TrimSpace(ac.Terminal.DarkThemePreset), "auto") {
												ac.Terminal.DarkThemePreset = "auto:dark"
											}
											ac.Terminal.ThemePreset = ac.Terminal.DarkThemePreset
										case "light":
											if strings.TrimSpace(ac.Terminal.LightThemePreset) == "" || strings.EqualFold(strings.TrimSpace(ac.Terminal.LightThemePreset), "auto") {
												ac.Terminal.LightThemePreset = "auto:light"
											}
											ac.Terminal.ThemePreset = ac.Terminal.LightThemePreset
										case "dual":
											if strings.TrimSpace(ac.Terminal.LightThemePreset) == "" || strings.EqualFold(strings.TrimSpace(ac.Terminal.LightThemePreset), "auto") {
												ac.Terminal.LightThemePreset = "auto:light"
											}
											if strings.TrimSpace(ac.Terminal.DarkThemePreset) == "" || strings.EqualFold(strings.TrimSpace(ac.Terminal.DarkThemePreset), "auto") {
												ac.Terminal.DarkThemePreset = "auto:dark"
											}
										}
									})
									if modeID == "dark" && m.ws.Appearance.ThemeFilter == "light" {
										m.ws.Appearance.ThemeFilter = "dark"
									} else if modeID == "light" && m.ws.Appearance.ThemeFilter == "dark" {
										m.ws.Appearance.ThemeFilter = "light"
									}
									m.ApplyTerminalThemeToAll()
									m.saveTerminalConfigAndNotify("terminal_appearance")
								})
						}
					})
				})

				ui.Show(func() bool {
					m.appearRev.Track()
					curMode := m.cfg().Terminal.NormalizedThemeMode()
					return curMode == "dark" || curMode == "light"
				}, func() {
					ui.Text(func() string {
						m.appearRev.Track()
						if m.cfg().Terminal.NormalizedThemeMode() == "dark" {
							return i18n.T("t_terminal_appearance_mode_dark_hint")
						}
						return i18n.T("t_terminal_appearance_mode_light_hint")
					}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				})

				ui.Show(func() bool {
					m.appearRev.Track()
					return m.cfg().Terminal.NormalizedThemeMode() == "dual"
				}, func() {
					ui.Row().Style(s.Padding(6, 8), s.Radius(8), s.Gap(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_terminal_appearance_picking_slot")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
						renderToggleChipReactive(p, kp+"-tslot-light",
							func() string {
								m.appearRev.Track()
								return i18n.Tf("t_terminal_appearance_slot_light", i18n.Args{"name": shortThemeName(m.cfg().Terminal.LightThemePreset)})
							},
							func() bool {
								m.appearRev.Track()
								return m.ws.Appearance.DualSlot == "light"
							},
							func() {
								m.ws.Appearance.DualSlot = "light"
								m.bumpAppear()
							})
						renderToggleChipReactive(p, kp+"-tslot-dark",
							func() string {
								m.appearRev.Track()
								return i18n.Tf("t_terminal_appearance_slot_dark", i18n.Args{"name": shortThemeName(m.cfg().Terminal.DarkThemePreset)})
							},
							func() bool {
								m.appearRev.Track()
								return m.ws.Appearance.DualSlot != "light"
							},
							func() {
								m.ws.Appearance.DualSlot = "dark"
								m.bumpAppear()
							})
					})
				})

				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					uikit.RenderPillButton(p, kp+"-imp-wt", uikit.IconDownload, i18n.T("t_terminal_appearance_import_wt_btn"), false, func() {
						m.ImportSchemesFromLocalWT()
						m.bumpAppear()
					})
					uikit.RenderPillButton(p, kp+"-imp-file", uikit.IconUpload, i18n.T("t_terminal_appearance_import_file_btn"), false, func() {
						m.OpenImportSchemesFileDialog()
						uikit.MarkScopedUpdate()
					})
					uikit.RenderPillButton(p, kp+"-imp-paste", uikit.IconCode, i18n.T("t_terminal_appearance_import_paste_btn"), false, func() {
						m.ws.Appearance.ImportModalOpen = true
						m.ws.Appearance.ImportErr = ""
						m.bumpAppear()
					})
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(6), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.TextInputBase(themeSearchSig).
					Placeholder(i18n.T("t_terminal_appearance_theme_search_placeholder")).Key(kp+"-theme-search").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.TextColor(p.Text)).
					Label(i18n.T("t_terminal_appearance_theme_search_label"))

				ui.Show(func() bool { return themeSearchSig.Get() != "" }, func() {
					clr := ui.ButtonBase().Key(kp+"-theme-search-clr").Style(uikit.SizeAttr(16, 16), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).Label(i18n.T("t_terminal_action_clear"))
					clr.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
					})
					clr.OnClick(func() {
						themeSearchSig.Set("")
					})
				})
			})

			ui.Row().Style(s.Gap(4), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for _, f := range []struct {
					id      string
					labelFn func() string
				}{
					{"all", func() string { return i18n.T("t_terminal_appearance_filter_all") }},
					{"featured", func() string { return i18n.T("t_terminal_appearance_filter_featured") }},
					{"custom", func() string {
						m.appearRev.Track()
						return i18n.Tf("t_terminal_appearance_filter_custom", i18n.Args{"count": len(m.ws.CustomSchemes)})
					}},
					{"dark", func() string { return i18n.T("t_terminal_appearance_tone_dark") }},
					{"light", func() string { return i18n.T("t_terminal_appearance_tone_light") }},
				} {
					filterID := f.id
					renderToggleChipReactive(p, kp+"-tf-"+filterID, f.labelFn, func() bool {
						m.appearRev.Track()
						return m.ws.Appearance.ThemeFilter == filterID
					}, func() {
						m.ws.Appearance.ThemeFilter = filterID
						m.bumpAppear()
					})
				}
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		renderThemeList := func(fill bool) {
			lst := ui.List(func() []terminalThemeCatalogItem {
				m.appearRev.Track()
				return m.filteredTerminalThemeCatalog(m.ensureThemeCatalogBuilt())
			}, func(it terminalThemeCatalogItem) string {
				return it.ID
			}, func(it terminalThemeCatalogItem, _ ui.ListRow) {
				item := it
				displayName := terminalThemeDisplayName(item)
				isSel := func() bool {
					m.appearRev.Track()
					return m.isThemeCatalogItemSelected(item)
				}

				hovered := ui.NewSignal(false)
				row := ui.ButtonBase().Key(kp+"-thcard-"+item.ID).Style(
					s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Justify(s.Start), s.Align(s.Center), s.Gap(9), s.Cursor(s.CursorPointer),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						if isSel() {
							return p.CardSelected
						}
						if hovered.Get() {
							return p.CardHover
						}
						return p.Card
					}),
					s.BorderColor(func() s.Color {
						if isSel() {
							return p.AccentBorder
						}
						if hovered.Get() {
							return p.BorderStrong
						}
						return p.Border
					}),
				).Label(displayName)
				row.OnHover(func(in bool) { hovered.Set(in) })

				row.Children(func() {
					ui.Row().Style(uikit.SizeAttr(40, 28), s.Radius(6), s.Background(item.Background), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Align(s.Center), s.Justify(s.Center), s.Gap(2), s.NoShrink(true)).Direction(ui.LeftToRight).
						Children(func() {
							ui.Text("Aa").Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(item.Foreground), s.SingleLine(true))
							ui.Box().Style(uikit.SizeAttr(2, 10), s.Radius(1), s.Background(item.Cursor))
						})

					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Text(displayName).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							ui.Show(isSel, func() {
								ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
							})
						})
						ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
							tone := i18n.T("t_terminal_appearance_tone_light")
							if item.IsDark {
								tone = i18n.T("t_terminal_appearance_tone_dark")
							}
							src := i18n.T("t_terminal_appearance_src_ghostty_builtin")
							if item.Source == "builtin" {
								src = i18n.T("t_terminal_appearance_src_eyecare_builtin")
							} else if item.Custom != nil {
								src = i18n.Tf("t_terminal_appearance_src_imported", i18n.Args{"source": terminalSchemeSourceLabel(item.Source)})
							}
							ui.Text(src+" · "+tone).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
						})
					})

					ui.Row().Style(s.Gap(2), s.NoShrink(true)).Children(func() {
						for _, sw := range item.Swatches {
							ui.Box().Style(uikit.SizeAttr(8, 16), s.Radius(2), s.Background(sw))
						}
					})

					if item.Custom != nil {
						delHover := ui.NewSignal(false)
						delBtn := ui.ButtonBase().Key(kp+"-thdel-"+item.ID).Style(
							uikit.SizeAttr(22, 22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
							s.Hover(s.Background(p.DangerSoft)),
						).Label(i18n.T("t_terminal_appearance_delete_imported_tip"))
						delBtn.OnHover(func(in bool) { delHover.Set(in) })
						delBtn.Children(func() {
							ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(func() s.Color {
								if delHover.Get() {
									return p.Danger
								}
								return p.TextMuted
							}))
						})
						delBtn.OnClick(uikit.Action(func() {
							m.DeleteCustomTerminalScheme(item.ID)
						}))
					}
				})

				row.OnClick(uikit.Action(func() {
					m.ApplyTerminalThemeSelection(item.ID)
				}))

				row.ContextMenu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_terminal_appearance_menu_set_always_dark")).Icon(uikit.MenuIconForSVG(uikit.IconMoon)).OnClick(uikit.Action(func() {
						m.updateCfg(func(ac *appcfg.Config) {
							ac.Terminal.ThemeMode = "dark"
							ac.Terminal.DarkThemePreset = item.ID
							ac.Terminal.ThemePreset = item.ID
						})
						m.ApplyTerminalThemeToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					}))
					menu.Item(i18n.T("t_terminal_appearance_menu_set_always_light")).Icon(uikit.MenuIconForSVG(uikit.IconSun)).OnClick(uikit.Action(func() {
						m.updateCfg(func(ac *appcfg.Config) {
							ac.Terminal.ThemeMode = "light"
							ac.Terminal.LightThemePreset = item.ID
							ac.Terminal.ThemePreset = item.ID
						})
						m.ApplyTerminalThemeToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					}))
					menu.Separator()
					menu.Item(i18n.T("t_terminal_appearance_menu_set_light")).Icon(uikit.MenuIconForSVG(uikit.IconSun)).OnClick(uikit.Action(func() {
						m.updateCfg(func(ac *appcfg.Config) {
							ac.Terminal.ThemeMode = "dual"
							ac.Terminal.LightThemePreset = item.ID
						})
						m.ApplyTerminalThemeToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					}))
					menu.Item(i18n.T("t_terminal_appearance_menu_set_dark")).Icon(uikit.MenuIconForSVG(uikit.IconMoon)).OnClick(uikit.Action(func() {
						m.updateCfg(func(ac *appcfg.Config) {
							ac.Terminal.ThemeMode = "dual"
							ac.Terminal.DarkThemePreset = item.ID
						})
						m.ApplyTerminalThemeToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					}))
					menu.Separator()
					menu.Item(i18n.T("t_terminal_appearance_menu_copy_ghostty")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
						sc := m.catalogItemToColorScheme(item)
						m.copyToClipboard(termkit.ExportGhosttyFormat(sc))
						m.toast(i18n.T("t_terminal_toast_copied_ghostty"), displayName, "info")
					}))
					menu.Item(i18n.T("t_terminal_appearance_menu_copy_wt")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
						sc := m.catalogItemToColorScheme(item)
						m.copyToClipboard(termkit.ExportWindowsTerminalJSON(sc))
						m.toast(i18n.T("t_terminal_toast_copied_wt_json"), displayName, "info")
					}))
					if item.Custom != nil {
						menu.Separator()
						menu.Item(i18n.T("t_terminal_appearance_menu_delete_custom")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
							m.DeleteCustomTerminalScheme(item.ID)
						}))
					}
				})
			})
			if fill {
				lst.Key(kp+"-theme-list").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6), s.Gap(5))
			} else {
				lst.Key(kp+"-theme-list").Style(s.Grow(1), s.MinHeight(0), s.Padding(8, 12), s.Gap(5))
			}
		}

		ui.DynamicOn(func() bool {
			m.appearRev.Track()
			return len(m.filteredTerminalThemeCatalog(m.ensureThemeCatalogBuilt())) == 0
		}, func(isEmpty bool) {
			if isEmpty {
				emptyStyle := []s.Attr{s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(24)}
				if inline {
					emptyStyle = append(emptyStyle, s.Width(s.Fill), s.Height(140))
				} else {
					emptyStyle = append(emptyStyle, s.Grow(1))
				}
				ui.Column().Style(emptyStyle...).Children(func() {
					ui.Icon(uikit.IconPalette).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_terminal_appearance_no_matching_themes")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
					ui.Show(func() bool {
						m.appearRev.Track()
						return m.ws.Appearance.ThemeFilter == "custom"
					}, func() {
						ui.Text(i18n.T("t_terminal_appearance_no_custom_themes_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
					})
				})
				return
			}

			if inline {
				winH := c.Size().Peek().Height
				listH := float32(420)
				if winH > 0 {
					listH = min(max(float32(360), winH-360), float32(680))
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(10, 14, 14, 14)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(listH), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(func() {
						renderThemeList(true)
					})
				})
			} else {
				renderThemeList(false)
			}
		})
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
	matchID := func(preset, defaultAuto string) bool {
		if strings.TrimSpace(preset) == "" || strings.EqualFold(strings.TrimSpace(preset), "auto") {
			return strings.EqualFold(it.ID, defaultAuto)
		}
		return strings.EqualFold(preset, it.ID)
	}
	switch cfg.Terminal.NormalizedThemeMode() {
	case "dark":
		return matchID(cfg.Terminal.DarkThemePreset, "auto:dark")
	case "light":
		return matchID(cfg.Terminal.LightThemePreset, "auto:light")
	case "dual":
		if m.ws.Appearance.DualSlot == "light" {
			return matchID(cfg.Terminal.LightThemePreset, "auto:light")
		}
		return matchID(cfg.Terminal.DarkThemePreset, "auto:dark")
	case "single":
		return strings.EqualFold(cfg.Terminal.ThemePreset, it.ID)
	default:
		return it.ID == "auto:dark" || it.ID == "auto:light"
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

func (m *Module) renderTerminalTypographyTab(p uikit.Palette, inline bool, kp string) {
	c := ui.Current()
	m.ensureSystemFontsLoaded(false)
	labelW := m.kvLabelWidth(56, 86)

	rootStyle := []s.Attr{s.Width(s.Fill)}
	if !inline {
		rootStyle = append(rootStyle, s.Grow(1), s.MinHeight(0))
	}
	initCfg := m.cfg()
	fbVal := initCfg.Terminal.FallbackFonts
	fbSig := uikit.BindString(&fbVal, func(fb string) {
		m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FallbackFonts = fb })
		m.ApplyTerminalFontToAll()
		m.saveTerminalConfigAndNotify("terminal_appearance")
	})
	featVal := initCfg.Terminal.FontFeatures
	featSig := uikit.BindString(&featVal, func(feat string) {
		m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontFeatures = feat })
		m.ApplyTerminalFontToAll()
		m.saveTerminalConfigAndNotify("terminal_appearance")
	})
	fontSearchSig := uikit.BindString(&m.ws.Appearance.FontSearch, func(string) {
		m.bumpAppear()
	})

	ui.Column().Style(rootStyle...).Children(func() {
		ui.Column().Unselectable().Style(s.Padding(10, 14, 8, 14), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Column().Style(s.Gap(8)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_size")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
					uikit.RenderPillButton(p, kp+"-fs-dec", nil, "-0.5", false, func() {
						if m.cfg().Terminal.FontSize > 10 {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontSize -= 0.5 })
							m.ApplyTerminalFontToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						}
					})

					ui.Text(func() string {
						m.appearRev.Track()
						return fmt.Sprintf("%.1f", m.cfg().Terminal.FontSize)
					}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Text))
					uikit.RenderPillButton(p, kp+"-fs-inc", nil, "+0.5", false, func() {
						if m.cfg().Terminal.FontSize < 24 {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontSize += 0.5 })
							m.ApplyTerminalFontToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						}
					})

					uikit.RenderPillButton(p, kp+"-fs-reset", nil, "12", false, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontSize = appcfg.DefaultTerminalFontSize })
						m.ApplyTerminalFontToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})

					ui.Spacer()

					ui.Text(i18n.T("t_terminal_font_ligatures")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					renderTerminalSwitchReactive(kp+"-ligatures", i18n.T("t_terminal_font_ligatures_label"), &m.appearRev, func() bool {
						return !m.cfg().Terminal.DisableLigatures
					}, func(ligOn bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableLigatures = !ligOn })
						m.ApplyTerminalFontToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_weight")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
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
						val := w.val
						lbl := w.label
						renderToggleChipReactive(p, fmt.Sprintf("%s-tw-%d", kp, val), func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.FontWeight == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontWeight = val })
							m.ApplyTerminalFontToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_line_height")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
					for _, lh := range []float32{1.00, 1.10, 1.15, 1.25, 1.35, 1.50} {
						val := lh
						lbl := fmt.Sprintf("%.2fx", val)
						renderToggleChipReactive(p, fmt.Sprintf("%s-tlh-%.2f", kp, val), func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return absFloat32(m.cfg().Terminal.LineHeight-val) < 0.02
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.LineHeight = val })
							m.ApplyTerminalFontToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_cell_width")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
					for _, cw := range []struct {
						val   float32
						label string
					}{
						{0.95, i18n.T("t_terminal_font_cell_compact")},
						{1.00, i18n.T("t_terminal_font_cell_standard")},
						{1.05, i18n.T("t_terminal_font_cell_relaxed")},
						{1.10, i18n.T("t_terminal_font_cell_wide")},
					} {
						val := cw.val
						lbl := cw.label
						renderToggleChipReactive(p, fmt.Sprintf("%s-tcw-%.2f", kp, val), func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return absFloat32(m.cfg().Terminal.CellWidth-val) < 0.02
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CellWidth = val })
							m.ApplyTerminalFontToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_font_contrast")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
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
						val := mc.val
						lbl := mc.label
						renderToggleChipReactive(p, fmt.Sprintf("%s-tmc-%.1f", kp, val), func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return absFloat32(m.cfg().Terminal.MinimumContrast-val) < 0.2
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.MinimumContrast = val })
							m.ApplyTerminalInteractionOnlyToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_terminal_font_fallback_stack")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
				ui.Row().Style(s.Grow(1), s.Height(28), s.Padding(0, 8), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
					ui.TextInputBase(fbSig).
						Placeholder("Cascadia Code, Consolas, Microsoft YaHei UI, monospace").Key(kp+"-fallback-fonts").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight).
						Label(i18n.T("t_terminal_font_fallback_label"))
				})
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_terminal_font_ot_features")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Width(labelW), s.NoShrink(true))
				ui.Row().Style(s.Grow(1), s.Height(28), s.Padding(0, 8), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
					ui.TextInputBase(featSig).
						Placeholder(i18n.T("t_terminal_font_ot_placeholder")).Key(kp+"-font-feat").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight).
						Label(i18n.T("t_terminal_font_ot_label"))
				})
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		ui.Column().Unselectable().Style(s.Padding(8, 14, 6, 14), s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(func() string {
						m.appearRev.Track()
						return i18n.Tf("t_terminal_font_system_fonts_count", i18n.Args{"count": len(m.ws.SystemFonts)})
					}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					renderToggleChipReactive(p, kp+"-tfont-mono",
						func() string {
							m.appearRev.Track()
							monoCount := 0
							for _, f := range m.ws.SystemFonts {
								if f.Monospace {
									monoCount++
								}
							}
							return i18n.Tf("t_terminal_font_filter_mono", i18n.Args{"count": monoCount})
						},
						func() bool {
							m.appearRev.Track()
							return m.ws.Appearance.FontOnlyMono
						},
						func() {
							m.ws.Appearance.FontOnlyMono = true
							m.bumpAppear()
						})
					renderToggleChipReactive(p, kp+"-tfont-all",
						func() string {
							m.appearRev.Track()
							return i18n.Tf("t_terminal_font_filter_all", i18n.Args{"count": len(m.ws.SystemFonts)})
						},
						func() bool {
							m.appearRev.Track()
							return !m.ws.Appearance.FontOnlyMono
						},
						func() {
							m.ws.Appearance.FontOnlyMono = false
							m.bumpAppear()
						})
					m.renderCompactIconBtn(p, kp+"-tfont-rescan", uikit.IconRefresh, i18n.T("t_terminal_font_rescan_tip"), false, func() {
						m.ensureSystemFontsLoaded(true)
						m.bumpAppear()
					})
				})

				ui.Show(func() bool {
					m.appearRev.Track()
					return strings.TrimSpace(m.ws.WTMeta.DefaultFont) != ""
				}, func() {
					renderToggleChipReactive(p, kp+"-tfont-wt-pick",
						func() string {
							m.appearRev.Track()
							return i18n.Tf("t_terminal_font_use_wt_default", i18n.Args{"font": strings.TrimSpace(m.ws.WTMeta.DefaultFont)})
						},
						func() bool {
							m.appearRev.Track()
							wtFont := strings.TrimSpace(m.ws.WTMeta.DefaultFont)
							return wtFont != "" && strings.EqualFold(termkit.PrimaryFontName(m.cfg().Terminal.FontFamily), wtFont)
						},
						func() {
							chosen := strings.TrimSpace(m.ws.WTMeta.DefaultFont)
							if chosen == "" {
								return
							}
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontFamily = chosen })
							m.ApplyTerminalFontToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(6), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.TextInputBase(fontSearchSig).
					Placeholder(i18n.T("t_terminal_font_search_placeholder")).Key(kp+"-font-search").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).
					Label(i18n.T("t_terminal_font_search_label"))

				ui.Show(func() bool { return fontSearchSig.Get() != "" }, func() {
					clr := ui.ButtonBase().Key(kp+"-font-search-clr").Style(uikit.SizeAttr(16, 16), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).Label(i18n.T("t_terminal_action_clear"))
					clr.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
					})
					clr.OnClick(func() {
						fontSearchSig.Set("")
					})
				})
			})
		})

		renderFontList := func(fill bool) {
			lst := ui.List(func() []termkit.SystemFont {
				m.appearRev.Track()
				return m.filteredSystemFonts()
			}, func(f termkit.SystemFont) string {
				return f.Family
			}, func(f termkit.SystemFont, _ ui.ListRow) {
				fontItem := f
				isSel := func() bool {
					m.appearRev.Track()
					curPrimary := termkit.PrimaryFontName(m.cfg().Terminal.FontFamily)
					return strings.EqualFold(curPrimary, fontItem.Family) || (fontItem.DisplayName != "" && strings.EqualFold(curPrimary, fontItem.DisplayName))
				}

				hovered := ui.NewSignal(false)
				row := ui.ButtonBase().Key(kp+"-sfont-"+fontItem.Family).Style(
					s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Justify(s.Start), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						if isSel() {
							return p.CardSelected
						}
						if hovered.Get() {
							return p.CardHover
						}
						return p.Card
					}),
					s.BorderColor(func() s.Color {
						if isSel() {
							return p.AccentBorder
						}
						if hovered.Get() {
							return p.BorderStrong
						}
						return p.Border
					}),
				).Label(fontItem.Label())
				row.OnHover(func(in bool) { hovered.Set(in) })
				row.Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(fontItem.Label()).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
							if fontItem.Monospace {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_terminal_font_badge_mono"))
							}
							ui.Show(isSel, func() {
								ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
							})
						})

						ui.Text(i18n.T("t_terminal_font_preview_sample")).
							Style(s.Font(func() string {
								return termkit.ComposeFontStack(fontItem.Family, fbSig.Get())
							}), s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
					})
				})
				row.OnClick(uikit.Action(func() {
					fam := fontItem.Family
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.FontFamily = fam })
					m.ApplyTerminalFontToAll()
					m.saveTerminalConfigAndNotify("terminal_appearance")
				}))
			})
			if fill {
				lst.Key(kp+"-font-list").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6), s.Gap(4))
			} else {
				lst.Key(kp+"-font-list").Style(s.Grow(1), s.MinHeight(0), s.Padding(4, 12, 10, 12), s.Gap(4))
			}
		}

		ui.DynamicOn(func() int {
			m.appearRev.Track()
			fonts := m.filteredSystemFonts()
			if m.ws.FontsLoading && len(fonts) == 0 {
				return 0
			}
			if len(fonts) == 0 {
				return 1
			}
			return 2
		}, func(state int) {
			if state == 0 || state == 1 {
				boxStyle := []s.Attr{s.Align(s.Center), s.Justify(s.Center)}
				if inline {
					boxStyle = append(boxStyle, s.Width(s.Fill), s.Height(100))
				} else {
					boxStyle = append(boxStyle, s.Grow(1))
				}
				msg := i18n.T("t_terminal_font_no_match")
				if state == 0 {
					msg = i18n.T("t_terminal_font_loading")
				}
				ui.Column().Style(boxStyle...).Children(func() {
					ui.Text(msg).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}

			if inline {
				winH := c.Size().Peek().Height
				listH := float32(360)
				if winH > 0 {
					listH = min(max(float32(320), winH-400), float32(620))
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(6, 14, 14, 14)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(listH), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(func() {
						renderFontList(true)
					})
				})
			} else {
				renderFontList(false)
			}
		})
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

func (m *Module) renderTerminalInteractionTab(p uikit.Palette, inline bool, kp string) {
	body := func() {
		ui.Column().Unselectable().Style(s.Padding(12, 14), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_terminal_interaction_cursor_title"), i18n.T("t_terminal_interaction_instant_hint"))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, cs := range []struct {
						id    string
						label string
					}{
						{"bar", i18n.T("t_terminal_interaction_cursor_bar")},
						{"block", i18n.T("t_terminal_interaction_cursor_block")},
						{"underline", i18n.T("t_terminal_interaction_cursor_underline")},
					} {
						styleID := cs.id
						lbl := cs.label
						renderToggleChipReactive(p, kp+"-tcur-"+styleID, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.CursorStyle == styleID
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CursorStyle = styleID })
							m.ApplyTerminalCursorToAll()
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_terminal_interaction_cursor_blink")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-tcur-blink", i18n.T("t_terminal_interaction_cursor_blink"), &m.appearRev, func() bool {
						return !m.cfg().Terminal.CursorNoBlink
					}, func(blink bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CursorNoBlink = !blink })
						m.ApplyTerminalCursorToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
			})

			m.renderTerminalScrollbarCard(p, kp)

			ui.Column().Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_terminal_interaction_padding_mouse_title"), "")
				ui.Text(i18n.T("t_terminal_appearance_shortcut_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_interaction_padding_label")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					for _, pp := range []struct {
						id    string
						label string
					}{
						{"compact", i18n.T("t_terminal_interaction_pad_compact")},
						{"comfortable", i18n.T("t_terminal_interaction_pad_comfortable")},
						{"spacious", i18n.T("t_terminal_interaction_pad_spacious")},
					} {
						preset := pp.id
						lbl := pp.label
						renderToggleChipReactive(p, kp+"-tpad-"+preset, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.PaddingPreset == preset
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.PaddingPreset = preset })
							m.saveTerminalConfigAndNotify("terminal_appearance")
							m.toast(i18n.T("t_terminal_toast_padding_updated"), i18n.T("t_terminal_toast_padding_updated_desc"), "info")
						})
					}
				})
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_terminal_interaction_copy_on_select")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-tcopy-sel", i18n.T("t_terminal_interaction_copy_on_select_label"), &m.appearRev, func() bool {
						return m.cfg().Terminal.CopyOnSelect
					}, func(val bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CopyOnSelect = val })
						m.ApplyTerminalInteractionOnlyToAll()
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_termcmd_interaction_vscode_jump")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-tvscode-jump", i18n.T("t_termcmd_interaction_vscode_jump_label"), &m.appearRev, func() bool {
						return !m.cfg().Terminal.DisableVSCodePathJump
					}, func(vscodeJump bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableVSCodePathJump = !vscodeJump })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Column().Style(s.Gap(5)).Children(func() {
					ui.Text(i18n.T("t_terminal_interaction_right_click_title")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
						for _, rc := range []struct {
							id    string
							label string
						}{
							{"menu", i18n.T("t_terminal_interaction_rc_menu")},
							{"copy_or_paste", i18n.T("t_terminal_interaction_rc_copy_or_paste")},
							{"paste", i18n.T("t_terminal_interaction_rc_paste")},
						} {
							action := rc.id
							lbl := rc.label
							renderToggleChipReactive(p, kp+"-trc-"+action, func() string { return lbl }, func() bool {
								m.appearRev.Track()
								return m.cfg().Terminal.RightClickAction == action
							}, func() {
								m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.RightClickAction = action })
								m.saveTerminalConfigAndNotify("terminal_appearance")
							})
						}
					})
				})
			})

			m.renderTerminalKeybindingsCard(p, kp)

			ui.Column().Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_term_alert_cfg_section"), i18n.T("t_term_alert_cfg_section_hint"))
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_term_alert_cfg_enable")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-talert-enable", i18n.T("t_term_alert_cfg_enable"), &m.appearRev, func() bool {
						return m.cfg().Terminal.BellNotifyEnabled()
					}, func(bellOn bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableBellNotify = !bellOn })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(i18n.T("t_term_alert_cfg_sound")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					uikit.RenderPillButton(p, kp+"-talert-sound-test", uikit.IconBell, i18n.T("t_term_alert_cfg_sound_test"), false, func() {
						m.PlayTerminalChimePreview()
						uikit.MarkScopedUpdate()
					})
					renderTerminalSwitchReactive(kp+"-talert-sound", i18n.T("t_term_alert_cfg_sound"), &m.appearRev, func() bool {
						return m.cfg().Terminal.NotifySoundEnabled()
					}, func(soundOn bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableNotifySound = !soundOn })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_term_alert_cfg_desktop")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-talert-desktop", i18n.T("t_term_alert_cfg_desktop"), &m.appearRev, func() bool {
						return m.cfg().NotifyDesktop
					}, func(val bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.NotifyDesktop = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_term_alert_cfg_idle_fallback")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-talert-idle", i18n.T("t_term_alert_cfg_idle_fallback"), &m.appearRev, func() bool {
						return m.cfg().Terminal.IdleAttentionFallback
					}, func(val bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.IdleAttentionFallback = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
			})

			m.renderTerminalEngineAndSessionCard(p, kp)
			m.renderTerminalPasteAndLinkSecurityCard(p, kp)
			m.renderTerminalVisualFXCard(p, kp)
			m.renderTerminalWindowOSCard(p, kp)

			ui.Column().Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_terminal_interaction_wt_sync_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					ui.Text(func() string {
						m.appearRev.Track()
						m.sidebarRev.Track()
						return i18n.Tn("t_terminal_interaction_wt_synced_profiles", len(m.ws.Profiles), nil)
					}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_terminal_interaction_wt_reuse_window")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
					renderTerminalSwitchReactive(kp+"-wt-reuse", i18n.T("t_terminal_interaction_wt_reuse_window_label"), &m.appearRev, func() bool {
						return m.cfg().Terminal.ReuseWTWindow
					}, func(val bool) {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ReuseWTWindow = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
					uikit.RenderPillButton(p, kp+"-rescan-wt", uikit.IconRefresh, i18n.T("t_terminal_interaction_rescan_wt_btn"), false, func() {
						m.refreshTerminalProfiles()
						m.bumpSidebar()
						m.bumpAppear()
						m.toast(i18n.T("t_terminal_toast_wt_resynced"), i18n.Tn("t_terminal_toast_wt_profiles_found", len(m.ws.Profiles), nil), "success")
					})
					uikit.RenderPillButton(p, kp+"-imp-wt-2", uikit.IconDownload, i18n.T("t_terminal_interaction_import_wt_btn"), false, func() {
						m.ImportSchemesFromLocalWT()
						m.bumpAppear()
					})
				})
			})
		})
	}
	if inline {
		body()
		return
	}
	ui.ScrollView().Key(kp+"-inter-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(body)
}

func (m *Module) renderTerminalScrollbarCard(p uikit.Palette, kp string) {
	ui.Column().Key(kp+"-sec-scrollbar").Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_term_cfg_scrollbar_title"), i18n.T("t_term_cfg_scrollbar_hint"))

		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_scrollbar_mode")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, opt := range []struct {
					id    string
					label string
				}{
					{"always", i18n.T("t_term_cfg_scrollbar_mode_always")},
					{"hover", i18n.T("t_term_cfg_scrollbar_mode_hover")},
					{"hidden", i18n.T("t_term_cfg_scrollbar_mode_hidden")},
				} {
					val := opt.id
					lbl := opt.label
					renderToggleChipReactive(p, kp+"-tsb-mode-"+val, func() string { return lbl }, func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.NormalizedScrollbarMode() == val
					}, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbarMode = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				}
			})
		})

		ui.Show(func() bool {
			m.appearRev.Track()
			return m.cfg().Terminal.NormalizedScrollbarMode() != "hidden"
		}, func() {
			ui.Column().Style(s.Gap(5)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_scrollbar_width")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))

					decBtn := ui.ButtonBase().Key(kp+"-tsb-dec").Style(
						s.Height(24), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
						s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
					).Disabled(func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.EffectiveScrollbarWidth() <= 4
					}).Label(i18n.T("t_term_cfg_scrollbar_width_dec"))
					decBtn.Children(func() {
						ui.Text("-1px").Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					})
					decBtn.OnClick(func() {
						next := max(4, m.cfg().Terminal.EffectiveScrollbarWidth()-1)
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbarWidth = next })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})

					renderBadgeReactive(p, p.AccentSoft, p.Accent, func() string {
						m.appearRev.Track()
						return fmt.Sprintf("%d px", m.cfg().Terminal.EffectiveScrollbarWidth())
					})

					incBtn := ui.ButtonBase().Key(kp+"-tsb-inc").Style(
						s.Height(24), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
						s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
					).Disabled(func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.EffectiveScrollbarWidth() >= 20
					}).Label(i18n.T("t_term_cfg_scrollbar_width_inc"))
					incBtn.Children(func() {
						ui.Text("+1px").Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					})
					incBtn.OnClick(func() {
						next := min(20, m.cfg().Terminal.EffectiveScrollbarWidth()+1)
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbarWidth = next })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				})
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, pr := range []struct {
						width int
						label string
					}{
						{4, i18n.T("t_term_cfg_scrollbar_size_slim")},
						{6, i18n.T("t_term_cfg_scrollbar_size_compact")},
						{10, i18n.T("t_term_cfg_scrollbar_size_standard")},
						{14, i18n.T("t_term_cfg_scrollbar_size_wide")},
						{18, i18n.T("t_term_cfg_scrollbar_size_extra")},
					} {
						val := pr.width
						lbl := pr.label
						renderToggleChipReactive(p, fmt.Sprintf("%s-tsb-w-%d", kp, val), func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.EffectiveScrollbarWidth() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbarWidth = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_scrollbar_style")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"rounded", i18n.T("t_term_cfg_scrollbar_style_rounded")},
						{"square", i18n.T("t_term_cfg_scrollbar_style_square")},
					} {
						val := opt.id
						lbl := opt.label
						renderToggleChipReactive(p, kp+"-tsb-st-"+val, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.NormalizedScrollbarStyle() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbarStyle = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_scrollbar_track")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"auto", i18n.T("t_term_cfg_scrollbar_track_auto")},
						{"always", i18n.T("t_term_cfg_scrollbar_track_always")},
						{"hidden", i18n.T("t_term_cfg_scrollbar_track_hidden")},
					} {
						val := opt.id
						lbl := opt.label
						renderToggleChipReactive(p, kp+"-tsb-tr-"+val, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.NormalizedScrollbarTrack() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbarTrack = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})
		})
	})
}

func clampTerminalScrollbackMB(mb int) int {
	if mb < appcfg.MinTerminalScrollbackMB {
		return appcfg.MinTerminalScrollbackMB
	}
	if mb > appcfg.MaxTerminalScrollbackMB {
		return appcfg.MaxTerminalScrollbackMB
	}
	return mb
}

func (m *Module) applyTerminalScrollbackCustomDraft() bool {
	raw := strings.TrimSpace(m.ws.Appearance.ScrollbackCustomDraft)
	raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.ToUpper(raw), "MB"), "M"))
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return false
	}
	clamped := clampTerminalScrollbackMB(parsed)
	m.ws.Appearance.ScrollbackCustomDraft = strconv.Itoa(clamped)
	m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbackMB = clamped })
	m.saveTerminalConfigAndNotify("terminal_appearance")
	return true
}

func (m *Module) renderTerminalEngineAndSessionCard(p uikit.Palette, kp string) {
	if m.ws.Appearance.ScrollbackCustomDraft == "" {
		if sb := m.cfg().Terminal.ScrollbackMB; sb > 0 {
			m.ws.Appearance.ScrollbackCustomDraft = strconv.Itoa(sb)
		}
	}
	customSBSig := uikit.BindString(&m.ws.Appearance.ScrollbackCustomDraft)
	firstSBRev := true
	ui.Watch(func() string {
		m.appearRev.Track()
		return m.ws.Appearance.ScrollbackCustomDraft
	}, func(ext, _ string) {
		if firstSBRev {
			firstSBRev = false
			return
		}
		if customSBSig.Peek() != ext {
			customSBSig.Set(ext)
		}
	})

	ui.Column().Key(kp+"-sec-engine").Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_term_cfg_sec_engine"), "")

		ui.Column().Style(s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_shell_integration")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
					ui.Text(i18n.T("t_term_cfg_shell_integration_desc")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				})
				renderTerminalSwitchReactive(kp+"-eng-si", i18n.T("t_term_cfg_shell_integration"), &m.appearRev, func() bool {
					return m.cfg().Terminal.ShellIntegrationEnabled()
				}, func(siOn bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableShellIntegration = !siOn })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_sticky_scroll")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
					ui.Text(i18n.T("t_term_cfg_sticky_scroll_desc")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				})
				renderTerminalSwitchReactive(kp+"-eng-sticky", i18n.T("t_term_cfg_sticky_scroll"), &m.appearRev, func() bool {
					return m.cfg().Terminal.StickyScrollEnabled()
				}, func(on bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableStickyScroll = !on })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Show(func() bool {
				m.appearRev.Track()
				return m.cfg().Terminal.StickyScrollEnabled()
			}, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_sticky_max_lines")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
					ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
						for _, n := range []int{1, 2, 3, 5} {
							cnt := n
							lbl := i18n.Tf("t_term_cfg_sticky_lines_n", i18n.Args{"n": cnt})
							renderToggleChipReactive(p, fmt.Sprintf("%s-sticky-ln-%d", kp, cnt), func() string { return lbl }, func() bool {
								m.appearRev.Track()
								return m.cfg().Terminal.EffectiveStickyScrollMaxLines() == cnt
							}, func() {
								m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.StickyScrollMaxLines = cnt })
								m.saveTerminalConfigAndNotify("terminal_appearance")
							})
						}
					})
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_scrollbar_cmd_marks")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
					ui.Text(i18n.T("t_term_cfg_scrollbar_cmd_marks_desc")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				})
				renderTerminalSwitchReactive(kp+"-eng-cmdmarks", i18n.T("t_term_cfg_scrollbar_cmd_marks"), &m.appearRev, func() bool {
					return m.cfg().Terminal.ScrollbarCommandMarksEnabled()
				}, func(on bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableScrollbarCommandMarks = !on })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_reload_env")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
					ui.Text(i18n.T("t_term_cfg_reload_env_desc")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				})
				renderTerminalSwitchReactive(kp+"-eng-reloadenv", i18n.T("t_term_cfg_reload_env"), &m.appearRev, func() bool {
					return m.cfg().Terminal.ReloadEnvEnabled()
				}, func(reOn bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableReloadEnv = !reOn })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_session_restore")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"layout_and_content", i18n.T("t_term_cfg_restore_full")},
						{"layout", i18n.T("t_term_cfg_restore_layout")},
						{"off", i18n.T("t_term_cfg_restore_off")},
					} {
						val := opt.id
						lbl := opt.label
						renderToggleChipReactive(p, kp+"-rest-"+val, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.NormalizedSessionRestoreMode() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.SessionRestoreMode = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_close_on_exit")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"never", i18n.T("t_term_cfg_close_never")},
						{"graceful", i18n.T("t_term_cfg_close_graceful")},
						{"automatic", i18n.T("t_term_cfg_close_auto")},
						{"always", i18n.T("t_term_cfg_close_always")},
					} {
						val := opt.id
						lbl := opt.label
						renderToggleChipReactive(p, kp+"-exit-"+val, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.NormalizedCloseOnExit() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.CloseOnExit = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Column().Style(s.Gap(5)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_scrollback_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1))
					renderBadgeReactive(p, p.AccentSoft, p.Accent, func() string {
						m.appearRev.Track()
						return i18n.Tf("t_term_cfg_scrollback_effective", i18n.Args{"mb": m.cfg().Terminal.EffectiveScrollbackMB()})
					})
				})
				ui.Text(i18n.T("t_term_cfg_scrollback_desc")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, preset := range []struct {
						mb    int
						label string
					}{
						{0, i18n.T("t_term_cfg_scrollback_auto")},
						{32, "32 MB"},
						{64, "64 MB"},
						{128, "128 MB"},
						{256, "256 MB"},
						{512, "512 MB"},
					} {
						val := preset.mb
						lbl := preset.label
						renderToggleChipReactive(p, fmt.Sprintf("%s-sb-%d", kp, val), func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.ScrollbackMB == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollbackMB = val })
							if val == 0 {
								m.ws.Appearance.ScrollbackCustomDraft = ""
							} else {
								m.ws.Appearance.ScrollbackCustomDraft = strconv.Itoa(val)
							}
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			box := ui.Row().Style(s.Width(170), s.MinHeight(30), s.Padding(3, 8), s.Align(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight)
			uikit.StyleInputBox(box, p, false)
			box.Children(func() {
				inp := ui.TextInputBase(customSBSig).
					Placeholder(i18n.T("t_term_cfg_scrollback_custom_ph")).
					OnSubmit(func() {
						m.applyTerminalScrollbackCustomDraft()
					})
				inp.Key(kp+"-sb-custom").Label(i18n.T("t_term_cfg_scrollback_title")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text))
			})
			uikit.RenderPillButton(p, kp+"-sb-apply", uikit.IconCheck, i18n.T("t_term_cfg_scrollback_apply"), false, func() {
				m.applyTerminalScrollbackCustomDraft()
			})
		})
		ui.Text(i18n.T("t_term_cfg_scrollback_restart_hint")).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted))

		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_scroll_mult")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
			for _, mv := range []float32{0.5, 1.0, 1.5, 2.0, 3.0} {
				val := mv
				lbl := fmt.Sprintf("%.1fx", val)
				renderToggleChipReactive(p, fmt.Sprintf("%s-sm-%.1f", kp, val), func() string { return lbl }, func() bool {
					m.appearRev.Track()
					return absFloat32(m.cfg().Terminal.EffectiveScrollMultiplier()-val) < 0.05
				}, func() {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ScrollMultiplier = val })
					m.ApplyTerminalInteractionOnlyToAll()
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			}
		})
	})
}

func (m *Module) renderTerminalPasteAndLinkSecurityCard(p uikit.Palette, kp string) {
	ui.Column().Key(kp+"-sec-security").Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_term_cfg_sec_security"), "")

		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_trim_paste")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
			renderTerminalSwitchReactive(kp+"-sec-trim", i18n.T("t_term_cfg_trim_paste"), &m.appearRev, func() bool {
				return m.cfg().Terminal.TrimPasteEnabled()
			}, func(trimOn bool) {
				m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableTrimPaste = !trimOn })
				m.saveTerminalConfigAndNotify("terminal_appearance")
			})
		})

		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_multiline_warn")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, opt := range []struct {
					id    string
					label string
				}{
					{"automatic", i18n.T("t_term_cfg_multiline_auto")},
					{"always", i18n.T("t_term_cfg_multiline_always")},
					{"never", i18n.T("t_term_cfg_multiline_never")},
				} {
					val := opt.id
					lbl := opt.label
					renderToggleChipReactive(p, kp+"-mlw-"+val, func() string { return lbl }, func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.NormalizedMultiLinePasteWarn() == val
					}, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.MultiLinePasteWarn = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				}
			})
		})

		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_large_paste_warn")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
			renderTerminalSwitchReactive(kp+"-sec-large", i18n.T("t_term_cfg_large_paste_warn"), &m.appearRev, func() bool {
				return m.cfg().Terminal.LargePasteWarnEnabled()
			}, func(largeOn bool) {
				m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableLargePasteWarn = !largeOn })
				m.saveTerminalConfigAndNotify("terminal_appearance")
			})
		})

		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_clipboard_read")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				for _, opt := range []struct {
					id    string
					label string
				}{
					{"ask", i18n.T("t_term_cfg_clip_ask")},
					{"allow", i18n.T("t_term_cfg_clip_allow")},
					{"deny", i18n.T("t_term_cfg_clip_deny")},
				} {
					val := opt.id
					lbl := opt.label
					renderToggleChipReactive(p, kp+"-cread-"+val, func() string { return lbl }, func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.NormalizedClipboardReadMode() == val
					}, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ClipboardReadMode = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				}
			})
		})

		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_disable_clip_write")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
			renderTerminalSwitchReactive(kp+"-sec-cwrite", i18n.T("t_term_cfg_disable_clip_write"), &m.appearRev, func() bool {
				return m.cfg().Terminal.DisableClipboardWrite
			}, func(val bool) {
				m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableClipboardWrite = val })
				m.saveTerminalConfigAndNotify("terminal_appearance")
			})
		})
	})
}

func (m *Module) renderTerminalVisualFXCard(p uikit.Palette, kp string) {
	initTC := m.cfg().Terminal

	ui.Column().Key(kp+"-sec-vfx").Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_term_cfg_sec_visual_fx"), "")

		ui.Column().Style(s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_unfocused_dim")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
				renderTerminalSwitchReactive(kp+"-vfx-dim", i18n.T("t_term_cfg_unfocused_dim"), &m.appearRev, func() bool {
					return m.cfg().Terminal.UnfocusedDimEnabled()
				}, func(dimOn bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableUnfocusedDim = !dimOn })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_shader_preset")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"none", i18n.T("t_term_cfg_shader_none")},
						{"retro_crt", i18n.T("t_term_cfg_shader_crt")},
						{"soft_glow", i18n.T("t_term_cfg_shader_glow")},
					} {
						val := opt.id
						lbl := opt.label
						renderToggleChipReactive(p, kp+"-shd-"+val, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.NormalizedShaderPreset() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ShaderPreset = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_term_cfg_vibrancy")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					ui.Text(i18n.T("t_term_cfg_vibrancy_restart_hint")).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted))
				})
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						id    string
						label string
					}{
						{"none", i18n.T("t_term_cfg_vibrancy_none")},
						{"mica", i18n.T("t_term_cfg_vibrancy_mica")},
						{"acrylic", i18n.T("t_term_cfg_vibrancy_acrylic")},
						{"tabbed", i18n.T("t_term_cfg_vibrancy_tabbed")},
					} {
						val := opt.id
						lbl := opt.label
						renderToggleChipReactive(p, kp+"-vib-"+val, func() string { return lbl }, func() bool {
							m.appearRev.Track()
							return m.cfg().Terminal.NormalizedWindowVibrancy() == val
						}, func() {
							m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.WindowVibrancy = val })
							m.saveTerminalConfigAndNotify("terminal_appearance")
						})
					}
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_opacity")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
				for _, ov := range []int{70, 85, 95, 100} {
					val := ov
					lbl := fmt.Sprintf("%d%%", val)
					renderToggleChipReactive(p, fmt.Sprintf("%s-op-%d", kp, val), func() string { return lbl }, func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.EffectiveBackgroundOpacity() == val
					}, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.BackgroundOpacity = val })
						if wc, ok := host.UseService[host.WindowControlPort](m.host); ok && wc != nil {
							wc.SetWindowOpacity(float64(val) / 100.0)
						}
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				}
			})
		})

		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_bg_image")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
				renderTerminalWatchedInput(p, kp+"-vfx-bgimg", initTC.BackgroundImagePath, i18n.T("t_term_cfg_bg_image_placeholder"), i18n.T("t_term_cfg_bg_image"), func(raw string) {
					val := strings.TrimSpace(raw)
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.BackgroundImagePath = val })
					m.invalidateTerminalBackgroundImage()
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})
		})

		ui.Column().Style(s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_bg_image_opacity")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
				for _, ov := range []float32{0.15, 0.22, 0.35, 0.50} {
					val := ov
					lbl := fmt.Sprintf("%d%%", int(val*100))
					renderToggleChipReactive(p, fmt.Sprintf("%s-bgop-%.2f", kp, val), func() string { return lbl }, func() bool {
						m.appearRev.Track()
						return absFloat32(m.cfg().Terminal.EffectiveBackgroundImageOpacity()-val) < 0.03
					}, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.BackgroundImageOpacity = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				}
			})

			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_bell_visual")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
				renderTerminalSwitchReactive(kp+"-vfx-bellflash", i18n.T("t_term_cfg_bell_visual"), &m.appearRev, func() bool {
					return m.cfg().Terminal.BellVisualFlash
				}, func(val bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.BellVisualFlash = val })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})
		})

		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_bell_sounds")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
				renderTerminalWatchedInput(p, kp+"-vfx-bellsounds", strings.Join(initTC.BellSounds, "; "), i18n.T("t_term_cfg_bell_sounds_placeholder"), i18n.T("t_term_cfg_bell_sounds"), func(raw string) {
					var list []string
					for _, tok := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' }) {
						if t := strings.TrimSpace(tok); t != "" {
							list = append(list, t)
						}
					}
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.BellSounds = list })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})
		})
	})
}

func (m *Module) renderTerminalWindowOSCard(p uikit.Palette, kp string) {
	initTC := m.cfg().Terminal

	ui.Column().Key(kp+"-sec-winos").Style(s.Gap(8), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_term_cfg_sec_window_os"), "")

		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(i18n.T("t_term_cfg_quake_shortcut")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.NoShrink(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
				renderTerminalWatchedInput(p, kp+"-wos-qkey", initTC.QuakeShortcut, "Win+`", i18n.T("t_term_cfg_quake_shortcut"), func(raw string) {
					val := strings.TrimSpace(raw)
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.QuakeShortcut = val })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})
		})

		ui.Column().Style(s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_quake_height")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
				for _, hv := range []int{35, 50, 65, 80} {
					val := hv
					lbl := fmt.Sprintf("%d%%", val)
					renderToggleChipReactive(p, fmt.Sprintf("%s-qh-%d", kp, val), func() string { return lbl }, func() bool {
						m.appearRev.Track()
						return m.cfg().Terminal.EffectiveQuakeHeightPercent() == val
					}, func() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.QuakeHeightPercent = val })
						m.saveTerminalConfigAndNotify("terminal_appearance")
					})
				}
			})

			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_quake_autohide")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
				renderTerminalSwitchReactive(kp+"-wos-qah", i18n.T("t_term_cfg_quake_autohide"), &m.appearRev, func() bool {
					return m.cfg().Terminal.QuakeAutoHideEnabled()
				}, func(ahOn bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableQuakeAutoHide = !ahOn })
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_wt_fragments")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
				renderTerminalSwitchReactive(kp+"-wos-wtfrag", i18n.T("t_term_cfg_wt_fragments"), &m.appearRev, func() bool {
					return m.cfg().Terminal.WTFragmentsEnabled()
				}, func(fragOn bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableWTFragments = !fragOn })
					m.refreshTerminalProfiles()
					m.bumpSidebar()
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_openssh_profiles")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
				renderTerminalSwitchReactive(kp+"-wos-sshprof", i18n.T("t_term_cfg_openssh_profiles"), &m.appearRev, func() bool {
					return m.cfg().Terminal.OpenSSHProfilesEnabled()
				}, func(sshOn bool) {
					m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.DisableOpenSSHProfiles = !sshOn })
					m.refreshTerminalProfiles()
					m.bumpSidebar()
					m.saveTerminalConfigAndNotify("terminal_appearance")
				})
			})

			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_term_cfg_explorer_menu")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
				renderTerminalSwitchReactive(kp+"-wos-expmenu", i18n.T("t_term_cfg_explorer_menu"), &m.appearRev, func() bool {
					if !m.disableDesktop() && !m.isDemo() {
						return uikit.IsExplorerContextMenuRegistered()
					}
					return m.cfg().Terminal.ExplorerContextMenu
				}, func(want bool) {
					if m.disableDesktop() || m.isDemo() {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ExplorerContextMenu = want })
						m.saveTerminalConfigAndNotify("terminal_appearance")
						return
					}
					var err error
					if want {
						exePath, _ := os.Executable()
						err = uikit.RegisterExplorerContextMenu(exePath, i18n.T("t_term_cfg_explorer_menu_label"))
					} else {
						err = uikit.UnregisterExplorerContextMenu()
					}
					if err != nil {
						m.toast(i18n.T("t_term_cfg_explorer_menu"), i18n.FormatError(err), "error")
					} else {
						m.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ExplorerContextMenu = want })
						m.saveTerminalConfigAndNotify("terminal_appearance")
						if want {
							m.toast(i18n.T("t_term_cfg_explorer_menu"), i18n.T("t_term_cfg_explorer_menu_on"), "success")
						} else {
							m.toast(i18n.T("t_term_cfg_explorer_menu"), i18n.T("t_term_cfg_explorer_menu_off"), "info")
						}
					}
				})
			})
		})
	})
}

func terminalKeyActionLabel(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case termkit.KeyActionInsertNewline:
		return i18n.T("t_terminal_kb_act_insert_newline")
	case termkit.KeyActionSendInput:
		return i18n.T("t_terminal_kb_act_send_input")
	case termkit.KeyActionSplitH:
		return i18n.T("t_terminal_kb_act_split_h")
	case termkit.KeyActionSplitV:
		return i18n.T("t_terminal_kb_act_split_v")
	case termkit.KeyActionClosePane:
		return i18n.T("t_terminal_kb_act_close_pane")
	case termkit.KeyActionNewTab:
		return i18n.T("t_terminal_kb_act_new_tab")
	case termkit.KeyActionClearScreen:
		return i18n.T("t_terminal_kb_act_clear_screen")
	case termkit.KeyActionSearch:
		return i18n.T("t_terminal_kb_act_search")
	case termkit.KeyActionSearchCommandHistory:
		return i18n.T("t_term_kb_search_command_history")
	case termkit.KeyActionCopyAll:
		return i18n.T("t_terminal_kb_act_copy_all")
	case termkit.KeyActionToggleGrid:
		return i18n.T("t_terminal_kb_act_toggle_grid")
	case termkit.KeyActionToggleServiceDrawer:
		return i18n.T("t_terminal_kb_act_toggle_service_drawer")
	case termkit.KeyActionSplitUp:
		return i18n.T("t_term_kb_split_up")
	case termkit.KeyActionSplitDown:
		return i18n.T("t_term_kb_split_down")
	case termkit.KeyActionSplitLeft:
		return i18n.T("t_term_kb_split_left")
	case termkit.KeyActionSplitRight:
		return i18n.T("t_term_kb_split_right")
	case termkit.KeyActionFocusLeft:
		return i18n.T("t_term_kb_focus_left")
	case termkit.KeyActionFocusRight:
		return i18n.T("t_term_kb_focus_right")
	case termkit.KeyActionFocusUp:
		return i18n.T("t_term_kb_focus_up")
	case termkit.KeyActionFocusDown:
		return i18n.T("t_term_kb_focus_down")
	case termkit.KeyActionFocusPrev:
		return i18n.T("t_term_kb_focus_prev")
	case termkit.KeyActionSwapPaneNext:
		return i18n.T("t_term_kb_swap_pane_next")
	case termkit.KeyActionMovePaneNewTab:
		return i18n.T("t_term_kb_move_pane_new_tab")
	case termkit.KeyActionToggleSplitOrientation:
		return i18n.T("t_term_kb_toggle_split_orientation")
	case termkit.KeyActionResizeLeft:
		return i18n.T("t_term_kb_resize_left")
	case termkit.KeyActionResizeRight:
		return i18n.T("t_term_kb_resize_right")
	case termkit.KeyActionResizeUp:
		return i18n.T("t_term_kb_resize_up")
	case termkit.KeyActionResizeDown:
		return i18n.T("t_term_kb_resize_down")
	case termkit.KeyActionToggleZoom:
		return i18n.T("t_term_kb_toggle_zoom")
	case termkit.KeyActionCloseOtherPanes:
		return i18n.T("t_term_kb_close_other_panes")
	case termkit.KeyActionToggleReadOnly:
		return i18n.T("t_term_kb_toggle_readonly")
	case termkit.KeyActionToggleBroadcast:
		return i18n.T("t_term_kb_toggle_broadcast")
	case termkit.KeyActionRestartConnection:
		return i18n.T("t_term_kb_restart_connection")
	case termkit.KeyActionDuplicateTab:
		return i18n.T("t_term_kb_duplicate_tab")
	case termkit.KeyActionCloseOtherTabs:
		return i18n.T("t_term_kb_close_other_tabs")
	case termkit.KeyActionRestoreLastClosed:
		return i18n.T("t_term_kb_restore_last_closed")
	case termkit.KeyActionExportBuffer:
		return i18n.T("t_term_kb_export_buffer")
	case termkit.KeyActionClearScrollback:
		return i18n.T("t_term_kb_clear_scrollback")
	case termkit.KeyActionOpenCWD:
		return i18n.T("t_term_kb_open_cwd")
	case termkit.KeyActionCopyLastOutput:
		return i18n.T("t_term_kb_copy_last_output")
	case termkit.KeyActionToggleShader:
		return i18n.T("t_term_kb_toggle_shader")
	case termkit.KeyActionOpacityUp:
		return i18n.T("t_term_kb_opacity_up")
	case termkit.KeyActionOpacityDown:
		return i18n.T("t_term_kb_opacity_down")
	case termkit.KeyActionToggleQuake:
		return i18n.T("t_term_kb_toggle_quake")
	case termkit.KeyActionTearOutTab:
		return i18n.T("t_term_kb_tear_out_tab")
	case termkit.KeyActionToggleAlwaysOnTop:
		return i18n.T("t_term_kb_toggle_always_on_top")
	case termkit.KeyActionToggleFullscreen:
		return i18n.T("t_term_kb_toggle_fullscreen")
	case termkit.KeyActionDebugTap:
		return i18n.T("t_term_kb_debug_tap")
	case termkit.KeyActionMultipleActions:
		return i18n.T("t_term_kb_multiple_actions")
	case termkit.KeyActionUnbound:
		return i18n.T("t_term_kb_unbound")
	default:
		return action
	}
}

func (m *Module) renderTerminalKeybindingsCard(p uikit.Palette, kp string) {
	ap := &m.ws.Appearance

	ui.Column().Key(kp+"-kb-card").Style(s.Gap(10), s.Padding(12), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_terminal_kb_section_title"), i18n.T("t_terminal_kb_section_hint"))

		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			uikit.RenderPrimaryAction(p, kp+"-kb-add", uikit.IconPlus, i18n.T("t_terminal_kb_btn_add"), func() {
				m.OpenNewTerminalKeybindingForm()
				m.bumpKeybindings()
			})
			uikit.RenderPillButton(p, kp+"-kb-import-wt", uikit.IconDownload, i18n.T("t_terminal_kb_btn_import_wt"), false, func() {
				m.ImportKeybindingsFromLocalWT()
				m.bumpKeybindings()
			})
			uikit.RenderPillButton(p, kp+"-kb-reset", uikit.IconRefresh, i18n.T("t_terminal_kb_btn_reset"), false, func() {
				m.ResetDefaultTerminalKeybindings()
				m.bumpKeybindings()
			})
		})

		type kbListKey struct {
			rev   uint64
			count int
		}
		ui.DynamicOn(func() kbListKey {
			m.appearRev.Track()
			return kbListKey{
				rev:   m.kbConfigRev,
				count: len(m.cfg().Terminal.Keybindings),
			}
		}, func(_ kbListKey) {
			cfg := m.cfg()
			if len(cfg.Terminal.Keybindings) == 0 {
				ui.Text(i18n.T("t_terminal_kb_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				return
			}
			ui.Column().Style(s.Gap(6)).Children(func() {
				for _, item := range cfg.Terminal.Keybindings {
					kb := item
					rowBg := p.SurfaceSub
					if kb.Disabled {
						rowBg = p.Canvas.Alpha(0.65)
					}

					ui.Row().Key(kp+"-kb-row-"+kb.ID).Style(s.Width(s.Fill), s.Padding(7, 9), s.Gap(8), s.Radius(7), s.Background(rowBg), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Wrap(true)).Children(func() {
						chordLbl := termkit.FormatKeyChordLabel(kb.Keys)
						if chordLbl == "" {
							chordLbl = kb.Keys
						}

						ui.Box().Style(s.Padding(2, 7), s.Radius(5), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
							ui.Text(chordLbl).Style(s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontSize(p.FS(11)), s.TextColor(p.Accent), s.SingleLine(true))
						})

						ui.Column().Style(s.Grow(1), s.MinWidth(120), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
								txtCol := p.Text
								if kb.Disabled {
									txtCol = p.TextMuted
								}
								ui.Text(terminalKeyActionLabel(kb.Action)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(txtCol), s.SingleLine(true))
								if kb.Action == termkit.KeyActionSendInput {
									disp := termkit.EncodeSendInputDisplay(string(termkit.DecodeSendInput(kb.Input)))
									uikit.RenderTinyTag(p, p.Canvas, p.TextSecondary, disp)
								}
							})
							if strings.TrimSpace(kb.Label) != "" {
								ui.Text(kb.Label).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
							}
						})

						renderTerminalSwitchReactive(kp+"-kb-sw-"+kb.ID, i18n.T("t_terminal_kb_toggle_a11y"), &m.appearRev, func() bool {
							for _, cur := range m.cfg().Terminal.Keybindings {
								if cur.ID == kb.ID {
									return !cur.Disabled
								}
							}
							return !kb.Disabled
						}, func(en bool) {
							m.ToggleTerminalKeybinding(kb.ID, en)
							m.bumpKeybindings()
						})
						uikit.RenderPillButton(p, kp+"-kb-ed-"+kb.ID, uikit.IconEdit, i18n.T("t_terminal_kb_btn_edit"), false, func() {
							m.OpenEditTerminalKeybindingForm(kb)
							m.bumpAppear()
						})
						uikit.RenderPillButton(p, kp+"-kb-rm-"+kb.ID, uikit.IconTrash, i18n.T("t_terminal_kb_btn_delete"), false, func() {
							m.DeleteTerminalKeybinding(kb.ID)
							m.bumpKeybindings()
						})
					})
				}
			})
		})

		ui.Show(func() bool {
			m.appearRev.Track()
			return ap.KeybindFormOpen
		}, func() {
			keysSig := uikit.BindString(&ap.KeybindKeysDraft)
			inputSig := uikit.BindString(&ap.KeybindInputDraft)
			labelSig := uikit.BindString(&ap.KeybindLabelDraft)
			firstDraftSync := true
			ui.Watch(func() [3]string {
				m.appearRev.Track()
				return [3]string{ap.KeybindKeysDraft, ap.KeybindInputDraft, ap.KeybindLabelDraft}
			}, func(v, _ [3]string) {
				if firstDraftSync {
					firstDraftSync = false
					return
				}
				if keysSig.Peek() != v[0] {
					keysSig.Set(v[0])
				}
				if inputSig.Peek() != v[1] {
					inputSig.Set(v[1])
				}
				if labelSig.Peek() != v[2] {
					labelSig.Set(v[2])
				}
			})

			ui.Column().Key(kp+"-kb-form").Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(9), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(i18n.T("t_terminal_kb_presets_label")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
					ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
						uikit.RenderPillButton(p, kp+"-kb-pre-se", uikit.IconBolt, i18n.T("t_terminal_kb_preset_shift_enter"), false, func() {
							m.ApplyTerminalKeybindingPreset("Shift+Enter", termkit.KeyActionInsertNewline, "", i18n.T("t_terminal_kb_preset_shift_enter"))
							m.bumpAppear()
						})
						uikit.RenderPillButton(p, kp+"-kb-pre-ae", uikit.IconBolt, i18n.T("t_terminal_kb_preset_alt_enter"), false, func() {
							m.ApplyTerminalKeybindingPreset("Alt+Enter", termkit.KeyActionSendInput, `\x1b\r`, i18n.T("t_terminal_kb_preset_alt_enter"))
							m.bumpAppear()
						})
						uikit.RenderPillButton(p, kp+"-kb-pre-cbs", uikit.IconBolt, i18n.T("t_terminal_kb_preset_ctrl_bs"), false, func() {
							m.ApplyTerminalKeybindingPreset("Ctrl+Backspace", termkit.KeyActionSendInput, `\x17`, i18n.T("t_terminal_kb_preset_ctrl_bs"))
							m.bumpAppear()
						})
						uikit.RenderPillButton(p, kp+"-kb-pre-sph", uikit.IconSplitH, i18n.T("t_terminal_kb_preset_split_h"), false, func() {
							m.ApplyTerminalKeybindingPreset("Alt+Shift+D", termkit.KeyActionSplitH, "", i18n.T("t_terminal_kb_preset_split_h"))
							m.bumpAppear()
						})
					})
				})

				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(i18n.T("t_terminal_kb_keys_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
							box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
							uikit.StyleInputBox(box, p, false)
							box.Children(func() {
								ui.TextInputBase(keysSig).Placeholder(i18n.T("t_terminal_kb_keys_placeholder")).
									Key(kp+"-kb-keys-in").Label(i18n.T("t_terminal_kb_keys_label")).
									Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
							})
						})
						renderPillButtonReactive(p, kp+"-kb-rec", uikit.IconKey,
							func() string {
								m.appearRev.Track()
								if ap.KeybindCapturing {
									return i18n.T("t_terminal_kb_btn_recording")
								}
								return i18n.T("t_terminal_kb_btn_record")
							},
							func() bool {
								m.appearRev.Track()
								return ap.KeybindCapturing
							},
							func() {
								ap.KeybindCapturing = !ap.KeybindCapturing
								ap.KeybindErr = ""
								m.bumpAppear()
							})
					})
					ui.Show(func() bool {
						m.appearRev.Track()
						return ap.KeybindCapturing
					}, func() {
						capBox := ui.Row().Key(kp+"-kb-capbox").Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 10), s.Radius(6), s.Background(p.AccentSoft), s.BorderWidth(1.2), s.BorderColor(p.Accent), s.Align(s.Center), s.Gap(6)).
							Focusable().AutoFocus().Ref(&ap.KeybindCaptureH)
						capBox.OnKey(func(ev ui.KeyEvent) bool {
							if ev.Key == ui.KeyEscape {
								ap.KeybindCapturing = false
								m.bumpAppear()
								return true
							}
							if chord, ok := termtheme.FormatUIKeyChord(ev.Mods, ev.Key); ok {
								ap.KeybindKeysDraft = termkit.FormatKeyChordLabel(chord)
								ap.KeybindCapturing = false
								ap.KeybindErr = ""
								m.bumpAppear()
								return true
							}
							return false
						})
						capBox.Children(func() {
							ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(i18n.T("t_terminal_kb_btn_recording")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
						})
					})
				})

				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(i18n.T("t_terminal_kb_action_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
						for _, act := range termkit.SupportedTerminalKeyActions {
							actID := act
							lbl := terminalKeyActionLabel(actID)
							renderToggleChipReactive(p, kp+"-kb-act-"+actID, func() string { return lbl }, func() bool {
								m.appearRev.Track()
								return ap.KeybindActionDraft == actID
							}, func() {
								ap.KeybindActionDraft = actID
								ap.KeybindErr = ""
								m.bumpAppear()
							})
						}
					})
				})

				ui.Show(func() bool {
					m.appearRev.Track()
					return ap.KeybindActionDraft == termkit.KeyActionSendInput || ap.KeybindActionDraft == termkit.KeyActionMultipleActions
				}, func() {
					ui.Column().Style(s.Gap(4)).Children(func() {
						uikit.RenderFieldLabel(p, i18n.T("t_terminal_kb_input_label"), i18n.T("t_terminal_kb_input_hint"))
						ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
							box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
							uikit.StyleInputBox(box, p, false)
							box.Children(func() {
								ui.TextInputBase(inputSig).Placeholder(i18n.T("t_terminal_kb_input_placeholder")).
									Key(kp+"-kb-input-in").Label(i18n.T("t_terminal_kb_input_label")).
									Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
							})
						})
					})
				})

				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(i18n.T("t_terminal_kb_note_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
					uikit.StyleInputBox(box, p, false)
					box.Children(func() {
						ui.TextInputBase(labelSig).Placeholder(i18n.T("t_terminal_kb_note_placeholder")).
							Key(kp+"-kb-note-in").Label(i18n.T("t_terminal_kb_note_label")).
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
					})
				})

				ui.Show(func() bool {
					m.appearRev.Track()
					return ap.KeybindErr != ""
				}, func() {
					ui.Text(func() string {
						m.appearRev.Track()
						return ap.KeybindErr
					}).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					uikit.RenderPillButton(p, kp+"-kb-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
						ap.KeybindFormOpen = false
						ap.KeybindCapturing = false
						ap.KeybindErr = ""
						m.bumpAppear()
					})
					uikit.RenderPrimaryAction(p, kp+"-kb-save", uikit.IconCheck, i18n.T("t_terminal_kb_btn_save"), func() {
						m.SaveTerminalKeybindingDraft()
						m.bumpKeybindings()
						m.bumpModal()
					})
				})
			})
		})
	})
}

func (m *Module) renderTerminalImportModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.appearRev.Track()
		return m.ws.Appearance.ImportModalOpen
	}, func() {
		c := ui.Current()
		winW := c.Size().Peek().Width
		modalW := m.kvLabelWidth(560, 592)
		if winW > 0 && winW-32 < modalW {
			modalW = max(float32(340), winW-32)
		}
		textSig := uikit.BindString(&m.ws.Appearance.ImportTextDraft)

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("term-import", uikit.DialogMaskLockOptions{
				OnClose: m.appearRev.Action(func() {
					m.ws.Appearance.ImportModalOpen = false
				}),
			})
			back := ui.Box().Key("term-import-backdrop").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Box().Key("term-import-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-import-card").Selectable().Style(s.Width(modalW), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 620, 24)), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_terminal_import_modal_title"))
				mask.BindPanel(card)

					card.Children(func() {
						ui.Row().Style(s.Height(44), s.Padding(0, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Icon(uikit.IconPalette).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent))
							ui.Text(i18n.T("t_terminal_import_modal_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "close-timp", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
								m.ws.Appearance.ImportModalOpen = false
								m.bumpAppear()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.Text(i18n.T("t_terminal_import_modal_formats_hint")).
								Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))

							uikit.RenderFieldLabel(p, i18n.T("t_terminal_import_modal_name_label"), i18n.T("t_terminal_import_modal_name_hint"))
							uikit.RenderStyledInput(p, "timp-name", &m.ws.Appearance.ImportNameDraft, i18n.T("t_terminal_import_modal_name_placeholder"), i18n.T("t_terminal_import_modal_name_a11y"), false)

							uikit.RenderFieldLabel(p, i18n.T("t_terminal_import_modal_raw_label"), i18n.T("t_terminal_import_modal_raw_hint"))

							ui.Box().Style(s.Width(s.Fill), s.Height(210), s.Padding(8, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Direction(ui.LeftToRight).
								Children(func() {
									ui.TextAreaBase(textSig).
										Placeholder(i18n.T("t_terminal_import_modal_raw_placeholder")).Key("timp-text").
										Style(s.Width(s.Fill), s.Height(s.Fill), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
										Label(i18n.T("t_terminal_import_modal_raw_label"))
								})

							ui.Show(func() bool {
								m.appearRev.Track()
								return m.ws.Appearance.ImportErr != ""
							}, func() {
								ui.Text(func() string {
									m.appearRev.Track()
									return m.ws.Appearance.ImportErr
								}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
							})

							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								uikit.RenderPillButton(p, "timp-file", uikit.IconUpload, i18n.T("t_terminal_import_modal_pick_file"), false, func() {
									m.ws.Appearance.ImportModalOpen = false
									m.bumpAppear()
									m.OpenImportSchemesFileDialog()
								})

								uikit.RenderPillButton(p, "timp-clip", uikit.IconCopy, i18n.T("t_terminal_import_modal_from_clipboard"), false, func() {
									if clip := strings.TrimSpace(c.Clipboard().Text()); clip != "" {
										m.ws.Appearance.ImportTextDraft = clip
										textSig.Set(clip)
										m.ws.Appearance.ImportErr = ""
										m.bumpAppear()
									}
								})

								ui.Spacer()
								uikit.RenderPillButton(p, "timp-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
									m.ws.Appearance.ImportModalOpen = false
									m.bumpAppear()
								})

								uikit.RenderPrimaryAction(p, "timp-ok", uikit.IconCheck, i18n.T("t_terminal_import_modal_submit"), func() {
									if err := m.ImportSchemesFromText(m.ws.Appearance.ImportTextDraft, m.ws.Appearance.ImportNameDraft); err != nil {
										m.ws.Appearance.ImportErr = i18n.FormatError(err)
										m.bumpAppear()
									} else {
										m.ws.Appearance.ImportModalOpen = false
										m.ws.Appearance.ImportNameDraft = ""
										m.ws.Appearance.ImportTextDraft = ""
										m.ws.Appearance.ImportErr = ""
										m.bumpAppear()
									}
								})
							})
						})
					})
				})
			})
		})
}

func renderTerminalWatchedInput(p uikit.Palette, key, initial, placeholder, a11yLabel string, onChange func(string)) *ui.TextInputElement {
	v := initial
	sig := uikit.BindString(&v, func(next string) {
		if onChange != nil {
			onChange(next)
		}
	})
	var inp *ui.TextInputElement
	box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp = ui.TextInputBase(sig).Placeholder(placeholder)
		inp.Key(key).Label(a11yLabel).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
	})
	return inp
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
