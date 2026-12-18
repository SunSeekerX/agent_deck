package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	hw "agent_deck/internal/modules/hardware_info"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func hwActiveAccentFG(p uikit.Palette) s.Color {
	if p.AccentActiveFG.A > 0 {
		return p.AccentActiveFG
	}
	return p.Accent
}

type hwHeaderKey struct {
	rev         uint64
	loaded      bool
	scanning    bool
	liveEnabled bool
	elapsedMs   int64
	scanErr     string
	hostName    string
	aiScore     int
	locale      string
}

type hwTabSlotKey struct {
	tab    int
	locale string
}

type hwLiveKey struct {
	rev         uint64
	liveEnabled bool
	locale      string
}

type hwContentKey struct {
	rev    uint64
	tab    int
	query  string
	locale string
}

func (m *Module) renderHardwareModule(p uikit.Palette) {
	if !m.ws.Loaded && !m.ws.Scanning {
		ui.Current().After(0, m.ensureScanned)
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(6, 10), s.Gap(5)).Children(func() {
		// 1. 紧凑单行顶栏：标题 + 扫描状态徽标 + 五页签切换 + 核心操作按钮合一（即使在 920px 最小内容宽度也保持单行不折行）
		ui.Row().Selectable().Style(
			s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Radius(8),
			s.Align(s.Center), s.Wrap(true), s.Background(p.Card),
			s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}),
			s.NoShrink(true),
		).Children(func() {
			// 标题与扫描毫秒徽标
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconHardware).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T("t_hw_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
				ui.DynamicOn(func() hwHeaderKey {
					m.headerRev.Track()
					return hwHeaderKey{
						rev:       m.headerRev.Peek(),
						loaded:    m.ws.Loaded,
						elapsedMs: m.ws.Snapshot.ElapsedMs,
						locale:    i18n.Active(),
					}
				}, func(hk hwHeaderKey) {
					if hk.loaded {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, fmt.Sprintf("%dms", hk.elapsedMs))
					}
				})
			})

			// 紧凑分段页签（默认总览已一屏呈现全机配置，其余页签用于深入明细）
			tabs := []struct {
				idx     int
				icon    *ui.SVG
				a11yKey string
			}{
				{hwTabOverview, uikit.IconHardware, "t_hw_tab_overview"},
				{hwTabCompute, uikit.IconEnv, "t_hw_tab_compute"},
				{hwTabGraphics, uikit.IconDisplay, "t_hw_tab_graphics"},
				{hwTabStorage, uikit.IconDisk, "t_hw_tab_storage"},
				{hwTabAI, uikit.IconSparkle, "t_hw_tab_ai"},
			}
			activeFG := hwActiveAccentFG(p)
			ui.Row().Style(s.Gap(3), s.Align(s.Center), s.Wrap(true)).Children(func() {
				for _, tb := range tabs {
					tabIdx := tb.idx
					ico := tb.icon
					a11yKey := tb.a11yKey
					btn := ui.ButtonBase().Key(fmt.Sprintf("pb-hw-tab-%d", tabIdx)).Style(
						s.MinHeight(22), s.Padding(1, 7), s.Radius(6),
						s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Background(func() s.Color {
							m.tabRev.Track()
							if m.ws.Tab == tabIdx {
								return p.AccentSoft
							}
							return s.Transparent
						}),
						s.Hover(s.Background(p.SurfaceSub.Alpha(0.75))),
					).Label(i18n.T(a11yKey))
					btn.Children(func() {
						fg := func() s.Color {
							m.tabRev.Track()
							if m.ws.Tab == tabIdx {
								return activeFG
							}
							return p.TextSecondary
						}
						if ico != nil {
							ui.Icon(ico).Style(uikit.SizeAttr(11, 11), s.TextColor(fg), s.NoShrink(true))
						}
						ui.Text(func() string {
							m.tabRev.Track()
							return i18n.T(a11yKey)
						}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
					})
					btn.OnClick(m.tabRev.Action(func() {
						m.ws.Tab = tabIdx
					}))
				}
			})

			ui.Spacer()

			// 右侧操作按钮组（动态按钮随状态刷新，导出菜单按钮独立常驻外层，避免扫描完成时销毁已展开菜单）
			ui.Row().Style(s.Gap(3), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.DynamicOn(func() hwHeaderKey {
					m.headerRev.Track()
					return hwHeaderKey{
						loaded:      m.ws.Loaded,
						scanning:    m.ws.Scanning,
						liveEnabled: m.ws.LiveEnabled,
						locale:      i18n.Active(),
					}
				}, func(_ hwHeaderKey) {
					ui.Row().Style(s.Gap(3), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
						renderCompactToolbarButton(p, "hw-rescan", uikit.IconRefresh, i18n.T("t_hw_btn_rescan"), m.ws.Scanning, func() {
							m.ScanAsync(true)
						})
						renderCompactToolbarButton(p, "hw-live-toggle", uikit.IconMonitor, i18n.T("t_hw_btn_live_toggle"), m.ws.LiveEnabled, func() {
							m.ToggleLiveMonitor()
						})
						renderCompactToolbarButton(p, "hw-copy-spec", uikit.IconCopy, i18n.T("t_hw_btn_copy_spec"), false, func() {
							if m.ws.Loaded {
								m.CopySpecSheetText()
							}
						})
					})
				})

				expBtn := ui.ButtonBase().Key("hw-export-menu").Style(
					s.MinHeight(22), s.Padding(1, 7), s.Radius(6),
					s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.Background(p.SurfaceSub.Alpha(0.72)),
					s.Hover(s.Background(p.SurfaceSub)),
				).Label(func() string {
					m.headerRev.Track()
					return i18n.T("t_hw_btn_export")
				})
				expBtn.Children(func() {
					ui.Icon(uikit.IconDownload).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextSecondary), s.NoShrink(true))
					ui.Text(func() string {
						m.headerRev.Track()
						return i18n.T("t_hw_btn_export")
					}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.SingleLine(true))
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.TextMuted), s.NoShrink(true))
				})
				expBtn.Menu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_hw_export_markdown")).Icon(uikit.MenuIconForSVG(uikit.IconFile)).OnClick(func() {
						m.ExportReportAsync("md")
					})
					menu.Item(i18n.T("t_hw_export_json")).Icon(uikit.MenuIconForSVG(uikit.IconSave)).OnClick(func() {
						m.ExportReportAsync("json")
					})
					menu.Separator()
					menu.Item(i18n.T("t_hw_copy_markdown")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(func() {
						m.CopySpecSheetMarkdown()
					})
				})
			})
		})

		// 扫描中或错误提示条（正常稳态高度为 0，不占垂直空间）
		ui.DynamicOn(func() hwHeaderKey {
			m.headerRev.Track()
			return hwHeaderKey{
				rev:      m.headerRev.Peek(),
				scanning: m.ws.Scanning,
				scanErr:  m.ws.ScanErr,
				locale:   i18n.Active(),
			}
		}, func(hk hwHeaderKey) {
			if hk.scanning {
				uikit.RenderBusyLoadingCard(p, "hw-busy", i18n.T("t_hw_busy_scanning"), i18n.T("t_hw_busy_hint"), "", "", false, 0, "", nil)
			} else if hk.scanErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(hk.scanErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			}
		})

		// 2. 当前子页签内容区（总览采用紧凑单屏 Bento 矩阵，极小窗口下仍保留平滑滚动兜底）
		ui.DynamicOn(func() hwTabSlotKey {
			m.tabRev.Track()
			return hwTabSlotKey{tab: m.ws.Tab, locale: i18n.Active()}
		}, func(tk hwTabSlotKey) {
			hwSV := ui.ScrollView().Key(fmt.Sprintf("hw-scroll-%d", tk.tab)).Style(s.Grow(1), s.MinHeight(0))
			uikit.AttachResponsiveWheelScroll(hwSV, nil)
			hwSV.Children(func() {
				ui.Column().Key(fmt.Sprintf("hw-tab-body-%d", tk.tab)).Style(s.Width(s.Fill), s.Padding(0, 1, 4, 1), s.Gap(5), uikit.PageEnterMotion).Children(func() {
					if tk.tab == hwTabOverview {
						m.renderLiveTelemetryStrip(p)
					}
					ui.DynamicOn(func() hwContentKey {
						m.contentRev.Track()
						uikit.TrackQuery()
						return hwContentKey{
							rev:    m.contentRev.Peek(),
							tab:    tk.tab,
							query:  m.searchQuery(),
							locale: i18n.Active(),
						}
					}, func(ck hwContentKey) {
						if !m.ws.Loaded {
							return
						}
						switch ck.tab {
						case hwTabOverview:
							m.renderOverviewTab(p, ck.query)
						case hwTabCompute:
							m.renderComputeTab(p, ck.query)
						case hwTabGraphics:
							m.renderGraphicsTab(p, ck.query)
						case hwTabStorage:
							m.renderStorageTab(p, ck.query)
						case hwTabAI:
							m.renderAITab(p)
						}
					})
				})
			})
		})
	})
}

func renderCompactToolbarButton(p uikit.Palette, key string, icon *ui.SVG, label string, active bool, onClick func()) {
	bg := p.SurfaceSub.Alpha(0.72)
	fg := p.Text
	iconFg := p.TextSecondary
	if active {
		bg = p.AccentSoft
		fg = hwActiveAccentFG(p)
		iconFg = fg
	}
	btn := ui.ButtonBase().Key(key).Style(
		s.MinHeight(22), s.Padding(1, 7), s.Radius(6),
		s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Background(bg),
		s.Hover(s.Background(p.SurfaceSub)),
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11, 11), s.TextColor(iconFg), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}

func renderCompactCardLink(p uikit.Palette, key string, icon *ui.SVG, label string, onClick func()) {
	btn := ui.ButtonBase().Key(key).Style(
		s.MinHeight(20), s.Padding(1, 6), s.Radius(5),
		s.Align(s.Center), s.Gap(3.5), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Background(p.SurfaceSub.Alpha(0.65)),
		s.Hover(s.Background(p.SurfaceSub)),
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextSecondary), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}

// renderLiveTelemetryStrip 渲染紧凑单条实时仪表 + 本地 AI 算力快览条（约 44px 高，仅随 liveRev 局部刷新）。
func (m *Module) renderLiveTelemetryStrip(p uikit.Palette) {
	ui.DynamicOn(func() hwLiveKey {
		m.liveRev.Track()
		return hwLiveKey{
			rev:         m.liveRev.Peek(),
			liveEnabled: m.ws.LiveEnabled,
			locale:      i18n.Active(),
		}
	}, func(_ hwLiveKey) {
		if !m.ws.Loaded {
			return
		}
		live := m.ws.Live
		snap := m.ws.Snapshot
		memUsed := live.MemUsedBytes
		memTotal := live.MemTotalBytes
		memPct := live.MemPercent
		if memTotal == 0 {
			memUsed = snap.Memory.UsedBytes
			memTotal = snap.Memory.TotalBytes
			memPct = snap.Memory.UsagePercent
		}
		uptimeSec := live.UptimeSec
		if uptimeSec == 0 {
			uptimeSec = snap.OS.UptimeSec
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
			// 1. CPU
			cpuColor := hwPercentColor(p, live.CPUPercent)
			m.renderCompactLiveTile(p, "hw-live-cpu", uikit.IconEnv, i18n.T("t_hw_live_cpu"),
				fmt.Sprintf("%.1f%%", live.CPUPercent),
				formatCoreSummary(snap.CPU),
				live.CPUPercent/100.0, cpuColor, nil)

			// 2. RAM
			memColor := hwPercentColor(p, memPct)
			m.renderCompactLiveTile(p, "hw-live-mem", uikit.IconLayers, i18n.T("t_hw_live_mem"),
				fmt.Sprintf("%.1f%%", memPct),
				fmt.Sprintf("%s / %s", hw.FormatBytesIEC(memUsed), hw.FormatBytesIEC(memTotal)),
				memPct/100.0, memColor, nil)

			// 3. GPU（优先展示主显卡 snap.GPUs[0] 对应的实时遥测，避免多卡排序后读错卡）
			gpuVal := "-"
			gpuSub := i18n.T("t_hw_live_no_telemetry")
			gpuRatio := 0.0
			gpuColor := p.Accent
			if len(snap.GPUs) > 0 && snap.GPUs[0].TelemetryAvailable {
				g := snap.GPUs[0]
				gpuVal = fmt.Sprintf("%d%%", g.UtilizationPct)
				gpuRatio = float64(g.UtilizationPct) / 100.0
				gpuColor = hwPercentColor(p, float64(g.UtilizationPct))
				if g.TempC > 0 || g.PowerW > 0 {
					gpuSub = i18n.Tf("t_hw_live_temp_power", i18n.Args{"temp": g.TempC, "power": fmt.Sprintf("%.0f", g.PowerW)})
				} else if g.VRAMBytes > 0 {
					gpuSub = i18n.Tf("t_hw_live_vram", i18n.Args{"used": hw.FormatBytesIEC(g.VRAMUsedBytes), "total": hw.FormatBytesIEC(g.VRAMBytes)})
				}
			} else if len(live.GPUs) > 0 && live.GPUs[0].Available {
				g := live.GPUs[0]
				gpuVal = fmt.Sprintf("%d%%", g.UtilizationPct)
				gpuRatio = float64(g.UtilizationPct) / 100.0
				gpuColor = hwPercentColor(p, float64(g.UtilizationPct))
				if g.TempC > 0 || g.PowerW > 0 {
					gpuSub = i18n.Tf("t_hw_live_temp_power", i18n.Args{"temp": g.TempC, "power": fmt.Sprintf("%.0f", g.PowerW)})
				} else if g.VRAMTotalBytes > 0 {
					gpuSub = i18n.Tf("t_hw_live_vram", i18n.Args{"used": hw.FormatBytesIEC(g.VRAMUsedBytes), "total": hw.FormatBytesIEC(g.VRAMTotalBytes)})
				}
			} else if len(snap.GPUs) > 0 {
				gpuVal = hw.FormatBytesIEC(snap.GPUs[0].VRAMBytes)
				gpuSub = snap.GPUs[0].Name
			}
			m.renderCompactLiveTile(p, "hw-live-gpu", uikit.IconMonitor, i18n.T("t_hw_live_gpu"),
				gpuVal, gpuSub, gpuRatio, gpuColor, nil)

			// 4. Uptime & Power
			upSub := i18n.T("t_hw_power_ac_desktop")
			batt := live.Battery
			if !batt.Present && snap.Battery.Present {
				batt = snap.Battery
			}
			if batt.Present {
				stKey := "t_hw_power_discharging"
				if batt.Charging {
					stKey = "t_hw_power_charging"
				} else if batt.ACOnline {
					stKey = "t_hw_power_ac"
				}
				upSub = i18n.Tf("t_hw_power_battery", i18n.Args{"pct": batt.Percent, "state": i18n.T(stKey)})
			}
			m.renderCompactLiveTile(p, "hw-live-up", uikit.IconClock, i18n.T("t_hw_live_uptime"),
				formatUptimeText(uptimeSec), upSub, 0, p.Cyan, nil)

			// 5. Local AI Readiness（点击直达 AI 适配矩阵）
			ai := snap.AIReadiness
			aiColor := p.Accent
			if ai.Score >= 80 {
				aiColor = p.Success
			} else if ai.Score < 45 {
				aiColor = p.Warning
			}
			aiSub := strings.TrimSpace(ai.RecommendedMaxParams)
			if ai.RecommendedBackend != "" {
				if aiSub != "" {
					aiSub += " · " + ai.RecommendedBackend
				} else {
					aiSub = ai.RecommendedBackend
				}
			}
			m.renderCompactLiveTile(p, "hw-live-ai", uikit.IconSparkle, i18n.T("t_hw_tab_ai"),
				fmt.Sprintf("%d/100", ai.Score), aiSub, float64(ai.Score)/100.0, aiColor, m.tabRev.Action(func() {
					m.ws.Tab = hwTabAI
				}))
		})
	})
}

func (m *Module) renderCompactLiveTile(p uikit.Palette, key string, icon *ui.SVG, title, value, sub string, ratio float64, accent s.Color, onClick func()) {
	renderInner := func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
			ui.Icon(icon).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(accent), s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
			ui.Text(value).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Text), s.NoShrink(true), s.SingleLine(true))
		})
		ui.Text(sub).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
		if ratio > 0 {
			renderThinProgressBar(p, ratio, accent)
		}
	}
	if onClick != nil {
		btn := ui.ButtonBase().Key(key).Style(
			s.Grow(1), s.MinWidth(145), s.Padding(5, 9), s.Radius(8),
			s.Align(s.Stretch), s.Cursor(s.CursorPointer),
			s.Background(p.Card), s.BorderWidth(1), s.BorderColor(accent.Alpha(0.28)),
			s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}),
			s.Hover(s.Background(p.CardHover), s.BorderColor(accent.Alpha(0.65))),
		).Label(title + " " + value)
		btn.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(renderInner)
		})
		btn.OnClick(onClick)
		return
	}
	ui.Column().Key(key).Selectable().Style(
		s.Grow(1), s.MinWidth(145), s.Padding(5, 9), s.Gap(2), s.Radius(8),
		s.Background(p.Card),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}),
	).Children(renderInner)
}

func renderThinProgressBar(p uikit.Palette, ratio float64, fill s.Color) {
	clamped := uikit.Clamp01(ratio)
	ui.Row().Style(s.Width(s.Fill), s.Height(3), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
		if clamped > 0 {
			ui.Box().Style(s.Width(s.Percent(float32(clamped * 100))), s.Height(s.Fill), s.Radius(99), s.Background(fill))
		}
	})
}

func renderProgressBar(p uikit.Palette, ratio float64, fill s.Color) {
	clamped := uikit.Clamp01(ratio)
	ui.Row().Style(s.Width(s.Fill), s.Height(4), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
		if clamped > 0 {
			ui.Box().Style(s.Width(s.Percent(float32(clamped * 100))), s.Height(s.Fill), s.Radius(99), s.Background(fill))
		}
	})
}

func hwPercentColor(p uikit.Palette, pct float64) s.Color {
	switch {
	case pct >= 85:
		return p.Danger
	case pct >= 65:
		return p.Warning
	default:
		return p.Accent
	}
}

func formatCoreSummary(cpu hw.CPUInfo) string {
	if cpu.PerfCores > 0 && cpu.EffCores > 0 {
		return i18n.Tf("t_hw_cores_hybrid", i18n.Args{
			"phys": cpu.PhysicalCores,
			"logi": cpu.LogicalCores,
			"perf": cpu.PerfCores,
			"eff":  cpu.EffCores,
		})
	}
	return i18n.Tf("t_hw_cores_plain", i18n.Args{
		"phys": cpu.PhysicalCores,
		"logi": cpu.LogicalCores,
	})
}

func formatUptimeText(sec uint64) string {
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	if days > 0 {
		return i18n.Tf("t_hw_uptime_days_hours", i18n.Args{"days": days, "hours": hours, "mins": mins})
	}
	return i18n.Tf("t_hw_uptime_hours_mins", i18n.Args{"hours": hours, "mins": mins})
}

func hwMatchesQuery(q string, fields ...string) bool {
	if q == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

// renderCompactSpecCard 用于总览一屏全览卡片（超紧凑内边距与低行高，确保整机规格一屏尽览）。
func (m *Module) renderCompactSpecCard(p uikit.Palette, key string, icon *ui.SVG, title, badge string, badgeBg, badgeFg s.Color, extraMeta, actionLabel string, actionIcon *ui.SVG, onAction func(), body func()) {
	ui.Column().Key(key).Selectable().Style(
		s.Width(s.Fill), s.Padding(6, 9), s.Gap(4), s.Radius(9),
		s.Background(p.Card),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
			}
			ui.Text(title).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			if badge != "" {
				uikit.RenderTinyTag(p, badgeBg, badgeFg, badge)
			}
			ui.Spacer()
			if extraMeta != "" {
				ui.Text(extraMeta).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true))
			}
			if actionLabel != "" && onAction != nil {
				renderCompactCardLink(p, key+"-act", actionIcon, actionLabel, onAction)
			}
		})
		if body != nil {
			body()
		}
	})
}

// renderSectionCard 用于详细子页签卡片，也保持紧凑现代间距。
func (m *Module) renderSectionCard(p uikit.Palette, key string, icon *ui.SVG, title, badge string, badgeBg, badgeFg s.Color, actionLabel string, actionIcon *ui.SVG, onAction func(), body func()) {
	ui.Column().Key(key).Selectable().Style(
		s.Grow(1), s.MinWidth(320), s.Padding(10, 13), s.Gap(7), s.Radius(10),
		s.Background(p.Card),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 4, Spread: 0, Color: p.ShadowCard}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			}
			ui.Text(title).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			if badge != "" {
				uikit.RenderTinyTag(p, badgeBg, badgeFg, badge)
			}
			ui.Spacer()
			if actionLabel != "" && onAction != nil {
				renderCompactCardLink(p, key+"-act", actionIcon, actionLabel, onAction)
			}
		})
		if body != nil {
			body()
		}
	})
}

func (m *Module) renderCompactKVRow(p uikit.Palette, label, val string, mono, copyable bool) {
	display := strings.TrimSpace(val)
	if display == "" {
		display = "-"
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(17), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.Width(82), s.NoShrink(true), s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
		m.renderInlineCopyText(p, label, display, 11, 500, p.Text, mono, copyable)
	})
}

func (m *Module) renderKVRow(p uikit.Palette, label, val string, mono, copyable bool) {
	display := strings.TrimSpace(val)
	if display == "" {
		display = "-"
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(20), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.Width(108), s.NoShrink(true), s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
		m.renderInlineCopyText(p, label, display, 11.5, 500, p.Text, mono, copyable)
	})
}

func (m *Module) renderInlineCopyText(p uikit.Palette, copyLabel, display string, fontSize float32, weight int, color s.Color, mono, copyable bool) {
	valAttrs := []s.Attr{s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(fontSize)), s.FontWeight(s.Weight(p.FW(weight))), s.TextColor(color), s.SingleLine(true)}
	if mono {
		valAttrs = append(valAttrs, s.Font(p.Mono()), s.FontFeatures("tnum"))
	}
	if copyable && display != "" && display != "-" {
		btn := ui.ButtonBase().Style(
			s.Grow(1), s.MinWidth(0), s.Padding(1, 4), s.Radius(4),
			s.Justify(s.Start), s.Align(s.Center), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.SurfaceSub)),
		).Label(display)
		btn.Children(func() {
			ui.Text(display).Style(valAttrs...)
		})
		btn.OnClick(func() {
			m.copyValue(copyLabel, display)
		})
		return
	}
	ui.Text(display).Style(valAttrs...)
}

func firstNonEmptyUI(vals ...string) string {
	for _, v := range vals {
		if str := strings.TrimSpace(v); str != "" {
			return str
		}
	}
	return "-"
}

var _ = host.ModuleDrivers
