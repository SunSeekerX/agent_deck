package ui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const editorPreviewSampleCode = `// Live preview: adjust TabSize, rulers (80/100/120), line height, whitespace, ligatures (!=, =>, <=)
package workspace

func BuildRoute(host string, port int) string {
	const longGuideReference = "Check column ruler alignment at 80, 100, and 120 characters right here -> OK"
	if host != "" && port >= 1024 && port <= 65535 {
		return host + ":" + string(rune(port)) // inline comment continues on Enter
	}
	return longGuideReference
}
`

func (m *Controller) updateEditorConfig(fn func(*appcfg.EditorConfig)) {
	if m == nil || m.host == nil || fn == nil {
		return
	}
	m.host.UpdateConfig(func(c *appcfg.Config) {
		fn(&c.Editor)
		c.Editor.Normalize()
	})
	uikit.SetEditorPrefs(m.host.Config().Editor)
	m.saveConfigAsync()
	if m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.ConfigChangedEvent{Reason: "editor_prefs"})
	}
	m.syncEditorInputsFromConfig()
	m.settingsRev.Bump()
}

func (m *Controller) resetAllEditorDefaults() {
	if m == nil || m.host == nil {
		return
	}
	m.host.UpdateConfig(func(c *appcfg.Config) {
		c.ResetEditorDefaults()
	})
	cfg := m.cfg()
	uikit.SetEditorFontSize(cfg.EffectiveEditorFontSize())
	uikit.SetEditorMinimapVisible(cfg.EditorMinimapEnabled())
	uikit.SetEditorPrefs(cfg.Editor)
	m.saveConfigAsync()
	if m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.ConfigChangedEvent{Reason: "editor_prefs"})
	}
	m.syncEditorInputsFromConfig()
	m.settingsRev.Bump()
}

func (m *Controller) syncEditorInputsFromConfig() {
	ec := m.cfg().Editor
	ec.Normalize()
	m.editorRulersInput = appcfg.FormatEditorRulers(ec.Rulers)
	m.editorRulersErr = ""
	m.editorTabSizeInput = strconv.Itoa(ec.EffectiveTabSize())
	m.editorFontFeaturesInput = strings.TrimSpace(ec.FontFeatures)
	m.editorInputsInited = true
}

func (m *Controller) commitEditorRulersInput() {
	cols, ok := appcfg.ParseEditorRulersInput(m.editorRulersInput)
	if !ok {
		m.editorRulersErr = i18n.T("t_set_ed_rulers_invalid")
		m.settingsRev.Bump()
		return
	}
	m.editorRulersErr = ""
	m.updateEditorConfig(func(e *appcfg.EditorConfig) {
		e.Rulers = slices.Clone(cols)
	})
}

func (m *Controller) commitEditorTabSizeInput() {
	n, err := strconv.Atoi(strings.TrimSpace(m.editorTabSizeInput))
	if err != nil || n < appcfg.MinEditorTabSize || n > appcfg.MaxEditorTabSize {
		m.editorTabSizeInput = strconv.Itoa(m.cfg().Editor.EffectiveTabSize())
		m.settingsRev.Bump()
		return
	}
	m.updateEditorConfig(func(e *appcfg.EditorConfig) {
		e.TabSize = n
	})
}

func (m *Controller) commitEditorFontFeaturesInput() {
	val := strings.TrimSpace(m.editorFontFeaturesInput)
	m.updateEditorConfig(func(e *appcfg.EditorConfig) {
		e.FontFeatures = val
	})
}

func (m *Controller) ensureEditorPreviewState() *editor.State {
	if m.editorPreviewBuf == nil {
		m.editorPreviewBuf = editor.NewBuffer(editorPreviewSampleCode)
	}
	if m.editorPreviewSt == nil {
		m.editorPreviewSt = &editor.State{
			Buffer:   m.editorPreviewBuf,
			ReadOnly: false,
		}
	}
	ec := m.cfg().Editor
	ec.Normalize()
	uikit.ApplyEditorPrefsToState(m.editorPreviewSt, ec, uikit.EditorPrefsApplyOptions{})
	return m.editorPreviewSt
}

// renderEditorSettingRow renders a compact single-row setting with non-default left energy bar highlight.
func renderEditorSettingRow(p uikit.Palette, label string, changed func() bool, body func()) {
	ui.Row().Style(
		style.Width(style.Fill),
		style.Padding(5, 8),
		style.Radius(6),
		style.Gap(8),
		style.Align(style.Center),
		style.Wrap(true),
		style.Background(func() style.Color {
			if changed != nil && changed() {
				return p.AccentSoft.Alpha(0.32)
			}
			return style.Transparent
		}),
		style.BorderWidth(style.Pad(0, 0, 0, 2.5).Logical()),
		style.BorderColor(func() style.Color {
			if changed != nil && changed() {
				return p.Accent
			}
			return style.Transparent
		}),
	).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(5), style.MinWidth(132), style.Grow(1)).Children(func() {
			if changed != nil {
				uikit.RenderNonDefaultDot(p, changed)
			}
			ui.Text(label).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))
		})
		if body != nil {
			body()
		}
	})
}

func (m *Controller) renderEditorSwitchRow(p uikit.Palette, key, label string, defaultOn bool, get func() bool, set func(bool)) {
	val := get()
	sig := uikit.BindBool(&val, func(v bool) {
		set(v)
	})
	ui.Watch(func() uint64 {
		m.settingsRev.Track()
		return m.settingsRev.Peek() ^ uikit.EditorPrefsRev().Get()
	}, func(_, _ uint64) {
		cur := get()
		if sig.Peek() != cur {
			val = cur
			sig.Set(cur)
		}
	})
	uikit.RenderTonedSwitchRowDefault(p, key, label, "", label, sig, defaultOn)
}

func (m *Controller) renderEditorChoiceRow(
	p uikit.Palette,
	keyPrefix string,
	label string,
	defaultVal string,
	get func() string,
	set func(string),
	opts []struct {
		id    string
		label string
	},
) {
	renderEditorSettingRow(p, label, func() bool {
		m.settingsRev.Track()
		return get() != defaultVal
	}, func() {
		ui.DynamicOn(func() struct {
			cur    string
			locale string
		} {
			m.settingsRev.Track()
			return struct {
				cur    string
				locale string
			}{get(), i18n.Active()}
		}, func(ck struct {
			cur    string
			locale string
		}) {
			ui.Row().Style(style.Gap(4), style.Wrap(true), style.Align(style.Center)).Children(func() {
				for _, opt := range opts {
					val := opt.id
					lbl := opt.label
					uikit.RenderToggleChip(p, keyPrefix+"-"+val, lbl, ck.cur == val, func() {
						set(val)
					})
				}
			})
		})
	})
}

// =========================================================================
// 分区 2.5：代码编辑器（独立全局编辑器偏好设置 + 实时预览）
// =========================================================================

func (m *Controller) renderSettingsSectionEditor(p uikit.Palette, secRad float32, secBg style.Color) {
	if !m.editorInputsInited {
		m.syncEditorInputsFromConfig()
		m.editorPreviewOpen = true
	}

	// 顶部单行紧凑工具条：已自定义计数 + 实时预览开关 + 一键恢复默认
	ui.Row().Key("set-ed-toolbar").Style(
		style.Width(style.Fill),
		style.Padding(8, 12),
		style.Radius(secRad),
		style.Background(secBg),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
		style.Align(style.Center),
		style.Gap(8),
		style.Wrap(true),
		style.NoShrink(true),
	).Children(func() {
		ui.DynamicOn(func() struct {
			customCount int
			previewOpen bool
			locale      string
		} {
			m.settingsRev.Track()
			_ = uikit.EditorFontRev().Get()
			_ = uikit.EditorMinimapRev().Get()
			_ = uikit.EditorPrefsRev().Get()
			return struct {
				customCount int
				previewOpen bool
				locale      string
			}{
				customCount: m.cfg().EditorCustomizedCount(),
				previewOpen: m.editorPreviewOpen,
				locale:      i18n.Active(),
			}
		}, func(tk struct {
			customCount int
			previewOpen bool
			locale      string
		}) {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				if tk.customCount > 0 {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_set_ed_custom_count", i18n.Args{"count": tk.customCount}))
				} else {
					uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_set_ed_all_default"))
				}
				ui.Spacer()
				uikit.RenderToggleChip(p, "set-ed-preview-toggle", i18n.T("t_set_ed_live_preview"), tk.previewOpen, func() {
					m.editorPreviewOpen = !m.editorPreviewOpen
					m.settingsRev.Bump()
				})
				resetBtn := uikit.RenderPillButton(p, "set-ed-reset-all", uikit.IconRefresh, i18n.T("t_set_ed_reset_defaults"), false, func() {
					if tk.customCount == 0 {
						return
					}
					m.resetAllEditorDefaults()
				})
				if tk.customCount == 0 {
					resetBtn.Disabled(true)
				}
			})
		})
	})

	// 交互式实时代码预览窗（直接响应字号/行高/连字/TabSize/行长线/行号/空白符/光标/小地图/换行）
	ui.Show(func() bool {
		m.settingsRev.Track()
		return m.editorPreviewOpen
	}, func() {
		st := m.ensureEditorPreviewState()
		ui.Column().Key("set-ed-preview-card").Style(
			style.Width(style.Fill),
			style.Height(176),
			style.Radius(secRad),
			style.Background(secBg),
			style.BorderWidth(1),
			style.BorderColor(p.Border),
			style.Overflow(style.Clip),
			style.NoShrink(true),
		).Children(func() {
			uikit.RenderEditorWithMinimap(st, p, uikit.EditorMinimapOptions{
				Key:                 "set-ed-live-preview",
				SkipAutoGlobalPrefs: true,
			})
			ui.Effect(func() {
				_ = uikit.EditorPrefsRev().Get()
				_ = uikit.EditorFontRev().Get()
				ec := m.cfg().Editor
				ec.Normalize()
				uikit.ApplyEditorPrefsToState(st, ec, uikit.EditorPrefsApplyOptions{})
				st.Refresh()
			})
		})
	})

	// -------------------------------------------------------------------------
	// 卡片 1：字体、字号与排版
	// -------------------------------------------------------------------------
	ui.Column().Key("set-ed-card-typo").Style(style.Gap(8), style.Padding(12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_set_ed_card_typography"), "")

		// 等宽代码字体（与外观共享，一键直达系统等宽字体选择器）
		renderEditorSettingRow(p, i18n.T("t_settings_monofont_title"), func() bool {
			m.settingsRev.Track()
			return strings.TrimSpace(m.cfg().MonoFontFamily) != ""
		}, func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					if mf := strings.TrimSpace(m.cfg().MonoFontFamily); mf != "" {
						return mf
					}
					return i18n.T("t_settings_font_system_default")
				}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
				uikit.RenderPillButton(p, "set-ed-pick-mono", uikit.IconCode, i18n.T("t_settings_font_pick_btn"), false, func() {
					m.OpenMonoFontPickerModal()
				})
			})
		})

		// 编辑器字号滑块与快捷预设
		curEdFS := m.cfg().EffectiveEditorFontSize()
		edFSSig := ui.NewSignal(float64(curEdFS))
		ui.Watch(uikit.EditorFontRev().Get, func(_, _ uint64) {
			cur := float64(uikit.EditorFontSize())
			if edFSSig.Peek() != cur {
				edFSSig.Set(cur)
			}
		})
		ui.Column().Style(style.Gap(5), style.Padding(2, 6)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				uikit.RenderNonDefaultDot(p, func() bool {
					return appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Get()))) != appcfg.DefaultEditorFontSize
				})
				ui.Text(i18n.T("t_settings_editor_fontsize_title")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
				ui.Text("Ctrl +/-/0").Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
				ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("%d px", appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Get()))))
					}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
				})
			})
			ui.Slider(edFSSig, float64(appcfg.MinEditorFontSize), float64(appcfg.MaxEditorFontSize)).Key("set-ed-fs-slider").
				Style(style.Width(style.Fill)).Label(i18n.T("t_settings_editor_fontsize_title")).OnChange(func() {
				next := appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Peek())))
				if next != m.cfg().EffectiveEditorFontSize() {
					uikit.SetEditorFontSize(next)
					m.updateConfig(func(c *appcfg.Config) { c.EditorFontSize = next })
					m.saveConfigAsync()
				}
			})
			ui.DynamicOn(func() int { return appcfg.ClampEditorFontSize(int(math.Round(edFSSig.Get()))) }, func(activeEdFS int) {
				ui.Row().Style(style.Gap(4), style.Wrap(true)).Children(func() {
					for _, sz := range []int{11, 12, 13, 14, 15, 16, 18, 20} {
						val := sz
						uikit.RenderToggleChip(p, fmt.Sprintf("set-ed-fs-%d", val), fmt.Sprintf("%dpx", val), activeEdFS == val, func() {
							edFSSig.Set(float64(val))
							uikit.SetEditorFontSize(val)
							m.updateConfig(func(c *appcfg.Config) { c.EditorFontSize = val })
							m.saveConfigAsync()
						})
					}
				})
			})
		})

		// 行高倍数
		m.renderEditorChoiceRow(p, "set-ed-lh", i18n.T("t_set_ed_line_height"), "1.50", func() string {
			return fmt.Sprintf("%.2f", m.cfg().Editor.EffectiveLineHeight())
		}, func(v string) {
			if f, err := strconv.ParseFloat(v, 32); err == nil {
				m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.LineHeight = float32(f) })
			}
		}, []struct {
			id    string
			label string
		}{
			{"1.20", "1.20"},
			{"1.35", "1.35"},
			{"1.50", "1.50"},
			{"1.65", "1.65"},
			{"1.80", "1.80"},
			{"2.00", "2.00"},
		})

		// 编程连字开关
		m.renderEditorSwitchRow(p, "set-ed-ligatures", i18n.T("t_set_ed_ligatures"), true, func() bool {
			return !m.cfg().Editor.DisableLigatures
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableLigatures = !on })
		})

		// 自定义 OpenType 字体特性
		var featSig *ui.Signal[string]
		renderEditorSettingRow(p, i18n.T("t_set_ed_font_features"), func() bool {
			m.settingsRev.Track()
			return strings.TrimSpace(m.cfg().Editor.FontFeatures) != ""
		}, func() {
			ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Width(168)).Children(func() {
					var inp *ui.TextInputElement
					inp, featSig = renderBoundInputSig(p, "set-ed-feat-in", &m.editorFontFeaturesInput, "+ss01, +cv05", i18n.T("t_set_ed_font_features"), false)
					inp.OnSubmit(uikit.Action(m.commitEditorFontFeaturesInput))
				})
				uikit.RenderPillButton(p, "set-ed-feat-apply", uikit.IconCheck, i18n.T("t_common_apply"), false, m.commitEditorFontFeaturesInput)
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek()
		}, func(_, _ uint64) {
			if featSig != nil && featSig.Peek() != m.editorFontFeaturesInput {
				featSig.Set(m.editorFontFeaturesInput)
			}
		})

		// 文件与差异小地图开关
		edMinimap := m.cfg().EditorMinimapEnabled()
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
		uikit.RenderTonedSwitchRowDefault(p, "set-ed-minimap-sec", i18n.T("t_settings_editor_minimap_title"), "", i18n.T("t_settings_editor_minimap_title"), edMMSig, true)
	})

	// -------------------------------------------------------------------------
	// 卡片 2：缩进、自动换行与行长指示线 (TabSize & Rulers)
	// -------------------------------------------------------------------------
	ui.Column().Key("set-ed-card-indent").Style(style.Gap(8), style.Padding(12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_set_ed_card_indent_rulers"), "")

		// 全局 TabSize（2 / 4 / 8 + 自定义 1..16）
		var tsSig *ui.Signal[string]
		renderEditorSettingRow(p, i18n.T("t_set_ed_tab_size"), func() bool {
			m.settingsRev.Track()
			return m.cfg().Editor.EffectiveTabSize() != appcfg.DefaultEditorTabSize
		}, func() {
			ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(func() int {
					m.settingsRev.Track()
					return m.cfg().Editor.EffectiveTabSize()
				}, func(curTS int) {
					ui.Row().Style(style.Gap(4)).Children(func() {
						for _, n := range []int{2, 4, 8} {
							val := n
							uikit.RenderToggleChip(p, fmt.Sprintf("set-ed-ts-%d", val), strconv.Itoa(val), curTS == val, func() {
								m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.TabSize = val })
							})
						}
					})
				})
				ui.Box().Style(style.Width(68)).Children(func() {
					var inp *ui.TextInputElement
					inp, tsSig = renderBoundInputSig(p, "set-ed-ts-custom", &m.editorTabSizeInput, "1..16", i18n.T("t_set_ed_tab_size"), false)
					inp.OnSubmit(uikit.Action(m.commitEditorTabSizeInput))
				})
				uikit.RenderPillButton(p, "set-ed-ts-apply", uikit.IconCheck, i18n.T("t_common_apply"), false, m.commitEditorTabSizeInput)
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek()
		}, func(_, _ uint64) {
			if tsSig != nil && tsSig.Peek() != m.editorTabSizeInput {
				tsSig.Set(m.editorTabSizeInput)
			}
		})

		// 全局缩进方式
		m.renderEditorChoiceRow(p, "set-ed-indent", i18n.T("t_set_ed_indent_style"), "detect", func() string {
			return m.cfg().Editor.NormalizedIndentStyle()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.IndentStyle = v })
		}, []struct {
			id    string
			label string
		}{
			{"detect", i18n.T("t_set_ed_indent_detect")},
			{"auto", i18n.T("t_set_ed_indent_auto")},
			{"spaces", i18n.T("t_set_ed_indent_spaces")},
			{"tabs", i18n.T("t_set_ed_indent_tabs")},
		})

		// 行长指示线 (Rulers)：预设芯片 + 任意逗号分隔列号自定义输入
		var rulersSig *ui.Signal[string]
		ui.Column().Style(style.Gap(4)).Children(func() {
			renderEditorSettingRow(p, i18n.T("t_set_ed_rulers"), func() bool {
				m.settingsRev.Track()
				return len(appcfg.NormalizeEditorRulers(m.cfg().Editor.Rulers)) > 0
			}, func() {
				ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
					ui.DynamicOn(func() struct {
						formatted string
						locale    string
					} {
						m.settingsRev.Track()
						return struct {
							formatted string
							locale    string
						}{appcfg.FormatEditorRulers(m.cfg().Editor.Rulers), i18n.Active()}
					}, func(rk struct {
						formatted string
						locale    string
					}) {
						ui.Row().Style(style.Gap(4), style.Wrap(true)).Children(func() {
							for _, preset := range []struct {
								id    string
								label string
								cols  []int
							}{
								{"off", i18n.T("t_codews_view_rulers_off"), nil},
								{"80", "80", []int{80}},
								{"100", "100", []int{100}},
								{"120", "120", []int{120}},
								{"80_120", "80, 120", []int{80, 120}},
							} {
								cols := preset.cols
								active := rk.formatted == appcfg.FormatEditorRulers(cols)
								uikit.RenderToggleChip(p, "set-ed-ruler-"+preset.id, preset.label, active, func() {
									m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.Rulers = slices.Clone(cols) })
								})
							}
						})
					})
					ui.Box().Style(style.Width(136)).Children(func() {
						var inp *ui.TextInputElement
						inp, rulersSig = renderBoundInputSig(p, "set-ed-rulers-custom", &m.editorRulersInput, "80, 100, 120", i18n.T("t_set_ed_rulers"), false)
						inp.OnSubmit(uikit.Action(m.commitEditorRulersInput))
					})
					uikit.RenderPillButton(p, "set-ed-rulers-apply", uikit.IconCheck, i18n.T("t_common_apply"), false, m.commitEditorRulersInput)
				})
			})
			ui.Show(func() bool {
				m.settingsRev.Track()
				return m.editorRulersErr != ""
			}, func() {
				ui.Text(func() string {
					m.settingsRev.Track()
					return m.editorRulersErr
				}).Style(style.Padding(0, 10), style.FontSize(p.FS(11)), style.TextColor(p.Danger))
			})
		})
		ui.Watch(func() uint64 {
			m.settingsRev.Track()
			return m.settingsRev.Peek()
		}, func(_, _ uint64) {
			if rulersSig != nil && rulersSig.Peek() != m.editorRulersInput {
				rulersSig.Set(m.editorRulersInput)
			}
		})

		// 默认自动换行 (SoftWrap)
		m.renderEditorSwitchRow(p, "set-ed-softwrap", i18n.T("t_set_ed_soft_wrap"), true, func() bool {
			return m.cfg().Editor.SoftWrapEnabled()
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.SetSoftWrapEnabled(on) })
		})

		// 软换行折行列宽
		m.renderEditorChoiceRow(p, "set-ed-wrapcol", i18n.T("t_set_ed_wrap_column"), "0", func() string {
			return strconv.Itoa(m.cfg().Editor.EffectiveWrapColumn())
		}, func(v string) {
			if n, err := strconv.Atoi(v); err == nil {
				m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.WrapColumn = n })
			}
		}, []struct {
			id    string
			label string
		}{
			{"0", i18n.T("t_set_ed_wrap_viewport")},
			{"80", "80"},
			{"100", "100"},
			{"120", "120"},
		})

		// 软换行续行缩进
		m.renderEditorChoiceRow(p, "set-ed-wrapind", i18n.T("t_set_ed_wrap_indent"), "same", func() string {
			return m.cfg().Editor.NormalizedWrapIndent()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.WrapIndent = v })
		}, []struct {
			id    string
			label string
		}{
			{"same", i18n.T("t_set_ed_wrap_indent_same")},
			{"none", i18n.T("t_set_ed_wrap_indent_none")},
			{"deeper", i18n.T("t_set_ed_wrap_indent_deeper")},
		})

		// .editorconfig 自动继承
		m.renderEditorSwitchRow(p, "set-ed-editorconfig", i18n.T("t_set_ed_editorconfig"), true, func() bool {
			return !m.cfg().Editor.DisableEditorConfig
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableEditorConfig = !on })
		})
	})

	// -------------------------------------------------------------------------
	// 卡片 3：视觉引导线、光标与滚动
	// -------------------------------------------------------------------------
	ui.Column().Key("set-ed-card-visual").Style(style.Gap(8), style.Padding(12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_set_ed_card_visual"), "")

		m.renderEditorChoiceRow(p, "set-ed-ln", i18n.T("t_codews_view_line_numbers"), "on", func() string {
			return m.cfg().Editor.NormalizedLineNumbers()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.LineNumbers = v })
		}, []struct {
			id    string
			label string
		}{
			{"on", i18n.T("t_codews_view_ln_on")},
			{"relative", i18n.T("t_codews_view_ln_relative")},
			{"off", i18n.T("t_codews_view_ln_off")},
		})

		m.renderEditorChoiceRow(p, "set-ed-ws", i18n.T("t_codews_view_whitespace"), "selection", func() string {
			return m.cfg().Editor.NormalizedWhitespace()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.Whitespace = v })
		}, []struct {
			id    string
			label string
		}{
			{"selection", i18n.T("t_codews_view_ws_selection")},
			{"boundary", i18n.T("t_codews_view_ws_boundary")},
			{"trailing", i18n.T("t_codews_view_ws_trailing")},
			{"all", i18n.T("t_codews_view_ws_all")},
			{"none", i18n.T("t_codews_view_ws_none")},
		})

		m.renderEditorChoiceRow(p, "set-ed-cursor", i18n.T("t_set_ed_cursor_shape"), "bar", func() string {
			return m.cfg().Editor.NormalizedCursorShape()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.CursorShape = v })
		}, []struct {
			id    string
			label string
		}{
			{"bar", i18n.T("t_set_ed_cursor_bar")},
			{"block", i18n.T("t_set_ed_cursor_block")},
			{"underline", i18n.T("t_set_ed_cursor_underline")},
		})

		m.renderEditorSwitchRow(p, "set-ed-indguides", i18n.T("t_codews_view_indent_guides"), true, func() bool {
			return !m.cfg().Editor.HideIndentGuides
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.HideIndentGuides = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-sticky", i18n.T("t_set_ed_sticky_scroll"), true, func() bool {
			return !m.cfg().Editor.DisableStickyScroll
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableStickyScroll = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-actline", i18n.T("t_set_ed_active_line"), true, func() bool {
			return !m.cfg().Editor.DisableActiveLine
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableActiveLine = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-folding", i18n.T("t_set_ed_folding"), true, func() bool {
			return !m.cfg().Editor.DisableFolding
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableFolding = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-keepsb", i18n.T("t_set_ed_keep_scrollbars"), false, func() bool {
			return m.cfg().Editor.KeepScrollbars
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.KeepScrollbars = on })
		})

		m.renderEditorSwitchRow(p, "set-ed-sbcarets", i18n.T("t_set_ed_scrollbar_carets"), true, func() bool {
			return !m.cfg().Editor.HideScrollbarCarets
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.HideScrollbarCarets = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-pastend", i18n.T("t_set_ed_scroll_past_end"), true, func() bool {
			return !m.cfg().Editor.DisableScrollPastEnd
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableScrollPastEnd = !on })
		})

		m.renderEditorChoiceRow(p, "set-ed-smargin", i18n.T("t_set_ed_scroll_margin"), "3", func() string {
			return strconv.Itoa(m.cfg().Editor.EffectiveScrollMarginLines())
		}, func(v string) {
			if n, err := strconv.Atoi(v); err == nil {
				m.updateEditorConfig(func(e *appcfg.EditorConfig) {
					if n == 0 {
						e.ScrollMargin = -1
					} else {
						e.ScrollMargin = n
					}
				})
			}
		}, []struct {
			id    string
			label string
		}{
			{"0", i18n.Tf("t_set_ed_lines_unit", i18n.Args{"n": 0})},
			{"3", i18n.Tf("t_set_ed_lines_unit", i18n.Args{"n": 3})},
			{"5", i18n.Tf("t_set_ed_lines_unit", i18n.Args{"n": 5})},
			{"8", i18n.Tf("t_set_ed_lines_unit", i18n.Args{"n": 8})},
		})
	})

	// -------------------------------------------------------------------------
	// 卡片 4：编辑行为与代码智能
	// -------------------------------------------------------------------------
	ui.Column().Key("set-ed-card-editing").Style(style.Gap(8), style.Padding(12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_set_ed_card_editing"), "")

		m.renderEditorSwitchRow(p, "set-ed-autoclose", i18n.T("t_set_ed_auto_close"), true, func() bool {
			return !m.cfg().Editor.DisableAutoClose
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableAutoClose = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-extcmt", i18n.T("t_set_ed_extend_comments"), true, func() bool {
			return !m.cfg().Editor.DisableExtendComments
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableExtendComments = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-hover", i18n.T("t_set_ed_pointer_hover"), true, func() bool {
			return !m.cfg().Editor.DisablePointerHover
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisablePointerHover = !on })
		})

		ui.Show(func() bool {
			m.settingsRev.Track()
			return !m.cfg().Editor.DisablePointerHover
		}, func() {
			m.renderEditorChoiceRow(p, "set-ed-hoverms", i18n.T("t_set_ed_hover_delay"), "600", func() string {
				return strconv.Itoa(m.cfg().Editor.EffectiveHoverDelayMs())
			}, func(v string) {
				if n, err := strconv.Atoi(v); err == nil {
					m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.HoverDelayMs = n })
				}
			}, []struct {
				id    string
				label string
			}{
				{"200", "200ms"},
				{"400", "400ms"},
				{"600", "600ms"},
				{"1000", "1000ms"},
			})
		})

		m.renderEditorSwitchRow(p, "set-ed-defclick", i18n.T("t_set_ed_definition_click"), true, func() bool {
			return !m.cfg().Editor.DisableDefinitionClick
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableDefinitionClick = !on })
		})

		m.renderEditorChoiceRow(p, "set-ed-mcmod", i18n.T("t_codews_multicursor_mod"), "alt", func() string {
			return m.cfg().Editor.NormalizedMultiCursorModifier()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.MultiCursorModifier = v })
		}, []struct {
			id    string
			label string
		}{
			{"alt", "Alt + Click"},
			{"cmd", "Ctrl + Click"},
		})

		m.renderEditorSwitchRow(p, "set-ed-vim", i18n.T("t_codews_vim_mode"), false, func() bool {
			return m.cfg().Editor.VimMode
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.VimMode = on })
		})

		m.renderEditorSwitchRow(p, "set-ed-emmet", "Emmet (Tab)", true, func() bool {
			return !m.cfg().Editor.DisableEmmet
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableEmmet = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-snippets", i18n.T("t_codews_snippets_title"), true, func() bool {
			return !m.cfg().Editor.DisableSnippets
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableSnippets = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-lsp", i18n.T("t_set_ed_lsp_enabled"), true, func() bool {
			return !m.cfg().Editor.DisableLSP
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableLSP = !on })
		})

		m.renderEditorSwitchRow(p, "set-ed-inlay", i18n.T("t_codews_lsp_inlay_hints"), true, func() bool {
			return !m.cfg().Editor.DisableInlayHints
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisableInlayHints = !on })
		})
	})

	// -------------------------------------------------------------------------
	// 卡片 5：保存、本地历史、标签与 Diff 偏好
	// -------------------------------------------------------------------------
	ui.Column().Key("set-ed-card-save").Style(style.Gap(8), style.Padding(12), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_set_ed_card_save_diff"), "")

		m.renderEditorChoiceRow(p, "set-ed-autosave", i18n.T("t_set_ed_autosave_mode"), "off", func() string {
			return m.cfg().Editor.NormalizedAutoSaveMode()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.AutoSaveMode = v })
		}, []struct {
			id    string
			label string
		}{
			{"off", i18n.T("t_codews_autosave_opt_off")},
			{"onFocusChange", i18n.T("t_codews_autosave_opt_focus")},
			{"afterDelay", i18n.T("t_codews_autosave_opt_delay")},
		})

		ui.Show(func() bool {
			m.settingsRev.Track()
			return m.cfg().Editor.NormalizedAutoSaveMode() == "afterDelay"
		}, func() {
			m.renderEditorChoiceRow(p, "set-ed-asdelay", i18n.T("t_set_ed_autosave_delay"), "1000", func() string {
				return strconv.Itoa(m.cfg().Editor.EffectiveAutoSaveDelayMs())
			}, func(v string) {
				if n, err := strconv.Atoi(v); err == nil {
					m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.AutoSaveDelayMs = n })
				}
			}, []struct {
				id    string
				label string
			}{
				{"500", "500ms"},
				{"1000", "1000ms"},
				{"2000", "2000ms"},
				{"3000", "3000ms"},
			})
		})

		m.renderEditorSwitchRow(p, "set-ed-fmtsave", i18n.T("t_codews_save_format_on_save"), false, func() bool {
			return m.cfg().Editor.FormatOnSave
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.FormatOnSave = on })
		})

		m.renderEditorSwitchRow(p, "set-ed-trimws", i18n.T("t_codews_save_trim_ws"), false, func() bool {
			return m.cfg().Editor.TrimTrailingOnSave
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.TrimTrailingOnSave = on })
		})

		m.renderEditorSwitchRow(p, "set-ed-finalnl", i18n.T("t_codews_save_final_nl"), false, func() bool {
			return m.cfg().Editor.InsertNewlineOnSave
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.InsertNewlineOnSave = on })
		})

		m.renderEditorChoiceRow(p, "set-ed-eol", i18n.T("t_set_ed_default_eol"), "LF", func() string {
			return m.cfg().Editor.NormalizedDefaultLineEnding()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DefaultLineEnding = v })
		}, []struct {
			id    string
			label string
		}{
			{"LF", "LF (\\n)"},
			{"CRLF", "CRLF (\\r\\n)"},
		})

		m.renderEditorChoiceRow(p, "set-ed-lhdays", i18n.T("t_set_ed_lh_days"), "30", func() string {
			return strconv.Itoa(m.cfg().Editor.EffectiveLocalHistoryRetentionDays())
		}, func(v string) {
			if n, err := strconv.Atoi(v); err == nil {
				m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.LocalHistoryRetentionDays = n })
			}
		}, []struct {
			id    string
			label string
		}{
			{"7", i18n.Tf("t_set_ed_days_unit", i18n.Args{"n": 7})},
			{"14", i18n.Tf("t_set_ed_days_unit", i18n.Args{"n": 14})},
			{"30", i18n.Tf("t_set_ed_days_unit", i18n.Args{"n": 30})},
			{"90", i18n.Tf("t_set_ed_days_unit", i18n.Args{"n": 90})},
		})

		m.renderEditorChoiceRow(p, "set-ed-lhmax", i18n.T("t_set_ed_lh_max"), "50", func() string {
			return strconv.Itoa(m.cfg().Editor.EffectiveLocalHistoryMaxEntries())
		}, func(v string) {
			if n, err := strconv.Atoi(v); err == nil {
				m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.LocalHistoryMaxEntries = n })
			}
		}, []struct {
			id    string
			label string
		}{
			{"20", "20"},
			{"50", "50"},
			{"100", "100"},
			{"200", "200"},
		})

		m.renderEditorChoiceRow(p, "set-ed-tabmode", i18n.T("t_set_ed_tab_mode"), "horizontal", func() string {
			return m.cfg().Editor.NormalizedTabMode()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.TabMode = v })
		}, []struct {
			id    string
			label string
		}{
			{"horizontal", i18n.T("t_set_ed_tab_horizontal")},
			{"vertical", i18n.T("t_set_ed_tab_vertical")},
		})

		m.renderEditorSwitchRow(p, "set-ed-prevtab", i18n.T("t_set_ed_preview_tabs"), true, func() bool {
			return !m.cfg().Editor.DisablePreviewTabs
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DisablePreviewTabs = !on })
		})

		m.renderEditorChoiceRow(p, "set-ed-difflayout", i18n.T("t_set_ed_diff_layout"), "split", func() string {
			return m.cfg().Editor.NormalizedDiffLayout()
		}, func(v string) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.DiffLayout = v })
		}, []struct {
			id    string
			label string
		}{
			{"split", i18n.T("t_set_ed_diff_split")},
			{"unified", i18n.T("t_set_ed_diff_unified")},
		})

		m.renderEditorSwitchRow(p, "set-ed-diffwrap", i18n.T("t_set_ed_diff_soft_wrap"), true, func() bool {
			return m.cfg().Editor.DiffSoftWrapEnabled()
		}, func(on bool) {
			m.updateEditorConfig(func(e *appcfg.EditorConfig) { e.SetDiffSoftWrapEnabled(on) })
		})
	})
}
