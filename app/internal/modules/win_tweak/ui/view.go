package ui

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/win_tweak"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderWinTweakModule(c *ui.Context, p uikit.Palette) {
	rep := m.wtWS.Report
	sys := rep.System
	modCnt, totalCnt := m.countModifiedWinTweaks()

	ui.Column(c).Grow(1).MinHeight(0).Padding(10, 16).Gap(9).Children(func() {
		// 1. 顶部系统态势与高频运维横幅
		ui.Row(c).Selectable().FillWidth().Padding(9, 13).Gap(10).Radius(11).AlignItems(ui.Center).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_wintweak_ui_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					if m.wtWS.Busy {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_busy"))
					} else if m.wtWS.Scanning {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_wintweak_ui_scanning"))
					} else if totalCnt > 0 {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_wintweak_ui_scanned_ms", i18n.Args{"ms": rep.ElapsedMs}))
					}
					if sys.IsAdmin {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_admin_ready"))
					} else {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_wintweak_ui_user_mode"))
					}
				})
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					osTxt := strings.TrimSpace(sys.OSName + " " + sys.DisplayVersion)
					if sys.FullBuild != "" {
						osTxt += " · Build " + sys.FullBuild
					}
					if osTxt != "" {
						ui.Text(c, osTxt).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).SingleLine()
					}
				})
			})
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				scanLbl := i18n.T("t_sysops_start_btn_refresh")
				if m.wtWS.Scanning {
					scanLbl = i18n.T("t_wintweak_ui_btn_scanning")
				}
				if uikit.RenderPillButton(c, p, "wt-rescan", uikit.IconRefresh, scanLbl, m.wtWS.Scanning) {
					m.ScanWinTweakAsync(true)
				}
				if !sys.IsAdmin {
					if uikit.RenderPillButton(c, p, "wt-relaunch-admin", uikit.IconShield, i18n.T("t_wintweak_ui_btn_relaunch_admin"), false) {
						m.RequestRelaunchAdmin()
					}
				}
				expLbl := i18n.T("t_wintweak_ui_btn_restart_explorer")
				if m.wtWS.Busy && m.wtWS.BusyToolID == "restart_explorer" {
					expLbl = i18n.T("t_wintweak_ui_btn_running")
				}
				if uikit.RenderPillButton(c, p, "wt-restart-exp", uikit.IconRefresh, expLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "restart_explorer") {
					m.RequestRestartExplorer()
				}
				if tool, ok := wintweak.FindQuickTool("defender_ui"); ok {
					if uikit.RenderPillButton(c, p, "wt-open-def", uikit.IconShield, i18n.T("t_wintweak_ui_btn_open_defender"), false) {
						m.LaunchWinQuickTool(tool)
					}
				}
				if totalCnt > 0 {
					if uikit.RenderPillButton(c, p, "wt-copy-rep", uikit.IconCopy, i18n.T("t_wintweak_ui_btn_copy_report"), false) {
						m.copyText(i18n.T("t_wintweak_ui_btn_copy_report"), wintweak.FormatSystemReport(rep))
					}
				}
			})
		})

		// 1.5 实时操作/扫描动态 Loading 进度横幅（确保每次点击都有清晰即时的反馈）
		if m.wtWS.Scanning || m.wtWS.Busy {
			m.renderWinTweakLoadingBanner(c, p)
		}

		// 2. 待生效操作提示条（重启资源管理器 / 注销 / 重启电脑）
		if m.wtWS.PendingEffect != "" {
			msgKey := "t_wintweak_ui_effect_banner_explorer"
			if m.wtWS.PendingEffect == wintweak.EffectReboot {
				msgKey = "t_wintweak_ui_effect_banner_reboot"
			} else if m.wtWS.PendingEffect == wintweak.EffectSignOut {
				msgKey = "t_wintweak_ui_effect_banner_signout"
			}
			ui.Row(c).Selectable().FillWidth().Padding(7, 12).Gap(8).Radius(9).
				Background(p.AccentSoft).Border(1, p.AccentBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconSparkle).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T(msgKey)).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).TextColor(p.Text).Grow(1)
				if m.wtWS.PendingEffect == wintweak.EffectExplorer {
					if uikit.RenderPrimaryAction(c, p, "wt-banner-exp", uikit.IconRefresh, i18n.T("t_wintweak_ui_btn_restart_explorer")) {
						m.RequestRestartExplorer()
					}
				}
				if uikit.RenderPillButton(c, p, "wt-banner-dismiss", uikit.IconClose, i18n.T("t_wintweak_ui_btn_dismiss"), false) {
					m.wtWS.PendingEffect = ""
				}
			})
		}

		// 3. 顶部 4 枚精简态势 KPI 概览卡
		ui.Row(c).Gap(9).Shrink(0).Children(func() {
			uikit.RenderMetricTile(c, p,
				i18n.T("t_wintweak_ui_kpi_modified"),
				fmt.Sprintf("%d / %d", modCnt, totalCnt),
				i18n.T("t_wintweak_ui_kpi_modified_sub"),
				p.Accent,
			)
			ucpdVal := i18n.T("t_wintweak_ui_ucpd_val_on")
			ucpdCol := p.Cyan
			if sys.UCPDServiceDisabled {
				ucpdVal = i18n.T("t_wintweak_ui_ucpd_val_off")
				ucpdCol = p.Warning
			}
			uikit.RenderMetricTile(c, p,
				i18n.T("t_wintweak_ui_kpi_ucpd"),
				ucpdVal,
				uikit.TruncateText(sys.UCPDStatusLabel, 24),
				ucpdCol,
			)
			defVal := i18n.T("t_wintweak_ui_def_val_on")
			defCol := p.Success
			if !sys.DefenderPresent {
				defVal = i18n.T("t_wintweak_ui_def_val_missing")
				defCol = p.TextMuted
			} else if !sys.DefenderRealtime {
				defVal = i18n.T("t_wintweak_ui_def_val_off")
				defCol = p.Warning
			}
			uikit.RenderMetricTile(c, p,
				i18n.T("t_wintweak_ui_kpi_defender"),
				defVal,
				uikit.TruncateText(sys.DefenderStatusLabel, 24),
				defCol,
			)
			uikit.RenderMetricTile(c, p,
				i18n.T("t_wintweak_ui_kpi_snapshots"),
				i18n.Tf("t_wintweak_ui_kpi_snapshots_val", i18n.Args{"count": len(m.wtWS.Snapshots)}),
				i18n.T("t_wintweak_ui_kpi_snapshots_sub"),
				p.Success,
			)
		})

		// 4. 八大子页签导航条（调优 + 应用 + 工具快照 + Defender 排除 + 开机启动项）
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
			tabs := []struct {
				idx   int
				label string
				icon  *ui.SVG
			}{
				{winTweakTabOverview, i18n.T("t_wintweak_ui_tab_overview"), uikit.IconSparkle},
				{winTweakTabUI, i18n.T("t_wintweak_ui_tab_ui"), uikit.IconLayers},
				{winTweakTabPrivacy, i18n.T("t_wintweak_ui_tab_privacy"), uikit.IconShield},
				{winTweakTabSystem, i18n.T("t_wintweak_ui_tab_system"), uikit.IconSliders},
				{winTweakTabApps, i18n.T("t_wintweak_ui_tab_apps"), uikit.IconPackage},
				{winTweakTabTools, i18n.T("t_wintweak_ui_tab_tools"), uikit.IconHistory},
				{winTweakTabDefender, i18n.T("t_sysops_wt_tab_defender"), uikit.IconShield},
				{winTweakTabStartup, i18n.T("t_sysops_wt_tab_startup"), uikit.IconPlay},
			}
			for _, tb := range tabs {
				if uikit.RenderPillButton(c, p, fmt.Sprintf("wt-tab-%d", tb.idx), tb.icon, tb.label, m.wtWS.Tab == tb.idx) {
					m.wtWS.Tab = tb.idx
				}
			}
		})

		if rep.ScanError != "" {
			ui.Row(c).Selectable().FillWidth().Padding(8, 12).Gap(8).Radius(8).
				Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
				ui.Text(c, rep.ScanError).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
			})
		}

		// 首次进入且尚未探测完成时，展示居中的加载占位视图
		if m.wtWS.Scanning && totalCnt == 0 {
			ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
				ui.Icon(c, uikit.IconSliders).Size(30, 30).TextColor(p.Accent)
				ui.Text(c, i18n.T("t_wintweak_ui_scanning")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_wintweak_ui_busy_scanning_detail")).FontSize(p.FS(12)).TextColor(p.TextMuted)
			})
			return
		}

		// 若用户在顶部搜索框输入了关键词且在页签 0..3，直接跨全部分类即时检索所有调优项
		q := ""
		if m.host != nil && m.host.ActiveModule() == host.ModuleWinTweak {
			q = strings.TrimSpace(m.host.Query())
		}
		if q != "" && m.wtWS.Tab <= winTweakTabSystem {
			m.renderWinTweakGlobalSearch(c, p, q)
			return
		}

		switch m.wtWS.Tab {
		case winTweakTabOverview:
			m.renderWinTweakOverviewTab(c, p)
		case winTweakTabUI:
			m.renderWinTweakCategoryTab(c, p, []wintweak.Category{wintweak.CatExplorer, wintweak.CatTaskbar}, false)
		case winTweakTabPrivacy:
			m.renderWinTweakCategoryTab(c, p, []wintweak.Category{wintweak.CatPrivacy, wintweak.CatAIUpdate}, false)
		case winTweakTabSystem:
			m.renderWinTweakCategoryTab(c, p, []wintweak.Category{wintweak.CatDevPerf, wintweak.CatAdvanced}, true)
		case winTweakTabApps:
			m.renderWinTweakAppsTab(c, p, q)
		case winTweakTabDefender:
			m.renderWinTweakDefenderTab(c, p)
		case winTweakTabStartup:
			m.renderWinTweakStartupTab(c, p, q)
		default:
			m.renderWinTweakToolsAndSnapshotsTab(c, p, q)
		}
	})
}

func (m *Module) renderWinTweakOverviewTab(c *ui.Context, p uikit.Palette) {
	presets := wintweak.Presets()
	sys := m.wtWS.Report.System

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(12).Padding(0, 2, 16, 0).Children(func() {
			// 一、一键场景预设（2x2 卡片网格）
			ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
				ui.Icon(c, uikit.IconSparkle).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_presets_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			})

			for i := 0; i < len(presets); i += 2 {
				ui.Row(c).Gap(10).FillWidth().AlignItems(ui.Stretch).Children(func() {
					m.renderWinTweakPresetCard(c, p, presets[i])
					if i+1 < len(presets) {
						m.renderWinTweakPresetCard(c, p, presets[i+1])
					} else {
						ui.Box(c).Grow(1)
					}
				})
			}

			// 二、本机软硬件与安全态势卡片
			ui.Column(c).FillWidth().Padding(12, 14).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					ui.Icon(c, uikit.IconMonitor).Size(14, 14).TextColor(p.Cyan).Shrink(0)
					ui.Text(c, i18n.T("t_wintweak_ui_hw_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if uikit.RenderPillButton(c, p, "wt-hw-copy", uikit.IconCopy, i18n.T("t_wintweak_ui_btn_copy_report"), false) {
						m.copyText(i18n.T("t_wintweak_ui_btn_copy_report"), wintweak.FormatSystemReport(m.wtWS.Report))
					}
				})
				memTxt := "-"
				if sys.MemoryTotalGB > 0 {
					memTxt = fmt.Sprintf("%.1f GB", sys.MemoryTotalGB)
				}
				wgTxt := i18n.T("t_wintweak_status_not_detected")
				if sys.WinGetAvailable {
					wgTxt = firstNonEmpty(sys.WinGetVersion, "OK")
				}
				kvPairs := [][2]string{
					{i18n.T("t_wintweak_ui_hw_os"), strings.TrimSpace(sys.OSName + " " + sys.DisplayVersion + " (Build " + firstNonEmpty(sys.FullBuild, "-") + ")")},
					{i18n.T("t_wintweak_ui_hw_cpu"), firstNonEmpty(sys.CPU, "-")},
					{i18n.T("t_wintweak_ui_hw_mem"), memTxt},
					{i18n.T("t_wintweak_ui_hw_gpu"), firstNonEmpty(sys.GPU, "-")},
					{i18n.T("t_wintweak_ui_hw_disk"), firstNonEmpty(sys.DiskSummary, "-")},
					{i18n.T("t_wintweak_ui_hw_winget"), wgTxt},
					{i18n.T("t_wintweak_ui_hw_ucpd"), firstNonEmpty(sys.UCPDStatusLabel, "-")},
					{i18n.T("t_wintweak_ui_hw_defender"), firstNonEmpty(sys.DefenderStatusLabel, "-")},
				}
				for i := 0; i < len(kvPairs); i += 2 {
					ui.Row(c).Gap(12).FillWidth().Children(func() {
						m.renderWinTweakKVCell(c, p, kvPairs[i][0], kvPairs[i][1])
						if i+1 < len(kvPairs) {
							m.renderWinTweakKVCell(c, p, kvPairs[i+1][0], kvPairs[i+1][1])
						}
					})
				}
			})

			// 三、快捷精选推荐开关（开发者与日常体验最常用 6 项）
			quickIDs := []string{
				"classic_context_menu", "show_file_ext", "taskbar_end_task",
				"disable_bing_web_search", "enable_long_paths", "disable_ucpd",
			}
			ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
				ui.Icon(c, uikit.IconBolt).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_quick_section_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			})
			for _, id := range quickIDs {
				if spec, ok := wintweak.FindSpec(id); ok {
					m.renderWinTweakCard(c, p, spec)
				}
			}
		})
	})
}

func (m *Module) renderWinTweakKVCell(c *ui.Context, p uikit.Palette, k, v string) {
	ui.Row(c).Grow(1).MinWidth(0).Padding(6, 9).Gap(8).Radius(7).Background(p.SurfaceSub).AlignItems(ui.Center).Children(func() {
		ui.Text(c, k).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Width(92).Shrink(0).SingleLine()
		ui.Text(c, v).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Grow(1).SingleLine()
	})
}

func (m *Module) renderWinTweakPresetCard(c *ui.Context, p uikit.Palette, preset wintweak.PresetSpec) {
	plan := wintweak.PreviewPlan(m.wtWS.Report.States, preset.Items)
	pending := 0
	for _, ch := range plan {
		if !ch.NoOp {
			pending++
		}
	}

	badgeBg, badgeFg := p.AccentSoft, p.Accent
	if preset.Risk == wintweak.RiskMedium {
		badgeBg, badgeFg = p.WarningSoft, p.Warning
	}

	card := ui.Column(c.Key("wt-preset-"+preset.ID)).Grow(1).MinWidth(0).Padding(12, 14).Gap(7)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
			ui.Text(c, preset.Title).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if preset.Badge != "" {
				uikit.RenderBadge(c, p, badgeBg, badgeFg, preset.Badge)
			}
		})
		ui.Text(c, preset.Subtitle).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(p.Accent).SingleLine()
		ui.Text(c, preset.Description).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
		ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(4, 0, 0, 0).Children(func() {
			if pending > 0 {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_wintweak_ui_presets_pending", i18n.Args{"count": pending}))
			} else {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_presets_all_done"))
			}
			ui.Spacer(c)
			isBusyPreset := m.wtWS.Busy && m.wtWS.BusyPresetID == preset.ID
			if isBusyPreset {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_applying"))
			} else if pending > 0 {
				if uikit.RenderPrimaryAction(c, p, "wt-apply-preset-"+preset.ID, uikit.IconSparkle, i18n.T("t_wintweak_ui_presets_apply")) {
					m.RequestApplyWinTweakPreset(preset)
				}
			} else {
				if uikit.RenderPillButton(c, p, "wt-apply-preset-"+preset.ID, uikit.IconCheck, i18n.T("t_wintweak_ui_presets_all_done"), false) {
					m.RequestApplyWinTweakPreset(preset)
				}
			}
		})
	})
}

func (m *Module) renderWinTweakRiskFilterBar(c *ui.Context, p uikit.Palette) {
	modCnt, _ := m.countModifiedWinTweaks()
	ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
		filters := []struct{ id, label string }{
			{"all", i18n.T("t_wintweak_ui_filter_all")},
			{"recommended", i18n.T("t_wintweak_ui_filter_recommended")},
			{"modified", i18n.Tf("t_wintweak_ui_filter_modified", i18n.Args{"count": modCnt})},
			{"low", i18n.T("t_wintweak_ui_filter_low")},
			{"medium", i18n.T("t_wintweak_ui_filter_medium")},
			{"high", i18n.T("t_wintweak_ui_filter_high")},
		}
		for _, f := range filters {
			if uikit.RenderToggleChip(c, p, "wtf-"+f.id, f.label, m.wtWS.RiskFilter == f.id) {
				m.wtWS.RiskFilter = f.id
			}
		}
	})
}

func (m *Module) matchesWinTweakFilter(spec wintweak.TweakSpec) bool {
	st := m.wtWS.Report.States[spec.ID]
	switch m.wtWS.RiskFilter {
	case "recommended":
		return spec.Recommended
	case "modified":
		return st.Modified
	case "low":
		return spec.Risk == wintweak.RiskLow
	case "medium":
		return spec.Risk == wintweak.RiskMedium
	case "high":
		return spec.Risk == wintweak.RiskHigh
	default:
		return true
	}
}

func (m *Module) renderWinTweakCategoryTab(c *ui.Context, p uikit.Palette, cats []wintweak.Category, includeDefenderCard bool) {
	m.renderWinTweakRiskFilterBar(c, p)

	catalog := wintweak.Catalog()
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(10).Padding(0, 2, 16, 0).Children(func() {
			shownAny := false
			for _, cat := range cats {
				var supportedGroup []wintweak.TweakSpec
				var unsupportedGroup []wintweak.TweakSpec
				for _, spec := range catalog {
					if spec.Category == cat && m.matchesWinTweakFilter(spec) {
						if st, ok := m.wtWS.Report.States[spec.ID]; ok && !st.Supported {
							unsupportedGroup = append(unsupportedGroup, spec)
						} else {
							supportedGroup = append(supportedGroup, spec)
						}
					}
				}
				group := append(supportedGroup, unsupportedGroup...)
				if len(group) == 0 && !(includeDefenderCard && cat == wintweak.CatAdvanced) {
					continue
				}
				shownAny = true
				ui.Row(c).AlignItems(ui.Center).Gap(7).Padding(4, 0, 0, 0).Children(func() {
					ui.Text(c, wintweak.CategoryLabel(cat)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", len(group)))
				})
				if includeDefenderCard && cat == wintweak.CatAdvanced {
					m.renderDefenderReadOnlyCard(c, p)
				}
				for _, spec := range group {
					m.renderWinTweakCard(c, p, spec)
				}
			}
			if !shownAny {
				m.renderWinTweakEmptyState(c, p)
			}
		})
	})
}

func (m *Module) renderWinTweakGlobalSearch(c *ui.Context, p uikit.Palette, q string) {
	lq := strings.ToLower(q)
	var supportedMatches []wintweak.TweakSpec
	var unsupportedMatches []wintweak.TweakSpec
	for _, spec := range wintweak.Catalog() {
		hay := strings.ToLower(spec.ID + " " + spec.Title + " " + spec.Subtitle + " " + spec.Description + " " +
			spec.InspectSummary + " " + spec.SourceRef + " " + wintweak.CategoryLabel(spec.Category))
		if strings.Contains(hay, lq) {
			if st, ok := m.wtWS.Report.States[spec.ID]; ok && !st.Supported {
				unsupportedMatches = append(unsupportedMatches, spec)
			} else {
				supportedMatches = append(supportedMatches, spec)
			}
		}
	}
	matches := append(supportedMatches, unsupportedMatches...)

	ui.Row(c).FillWidth().Padding(7, 12).Radius(8).Background(p.AccentSoft).Border(1, p.AccentBorder).
		AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconSearch).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.Tf("t_wintweak_ui_search_banner", i18n.Args{"query": q, "count": len(matches)})).
			FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Accent).Grow(1).SingleLine()
		if uikit.RenderPillButton(c, p, "wt-clr-q", uikit.IconClose, i18n.T("t_wintweak_ui_btn_reset_filter"), false) {
			if m.host != nil {
				m.host.SetQuery("")
			}
		}
	})

	if len(matches) == 0 {
		m.renderWinTweakEmptyState(c, p)
		return
	}
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(7).Padding(0, 2, 16, 0).Children(func() {
			for _, spec := range matches {
				m.renderWinTweakCard(c, p, spec)
			}
		})
	})
}

func (m *Module) renderWinTweakEmptyState(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Grow(1).Center().Gap(8).Padding(36, 0).Children(func() {
		ui.Icon(c, uikit.IconSliders).Size(28, 28).TextColor(p.TextMuted)
		ui.Text(c, i18n.T("t_wintweak_ui_empty_search")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
		if uikit.RenderPillButton(c, p, "wt-empty-reset", uikit.IconRefresh, i18n.T("t_wintweak_ui_btn_reset_filter"), false) {
			m.wtWS.RiskFilter = "all"
			if m.host != nil {
				m.host.SetQuery("")
			}
		}
	})
}

func (m *Module) renderDefenderReadOnlyCard(c *ui.Context, p uikit.Palette) {
	sys := m.wtWS.Report.System
	ui.Row(c).FillWidth().Padding(10, 13).Gap(10).Radius(10).
		Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconShield).Size(20, 20).TextColor(p.Success).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_wintweak_ui_defender_card_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, sys.DefenderStatusLabel)
			})
			ui.Text(c, i18n.T("t_wintweak_ui_defender_card_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
		})
		if tool, ok := wintweak.FindQuickTool("defender_ui"); ok {
			if uikit.RenderPillButton(c, p, "wt-def-card-open", uikit.IconExternalLink, i18n.T("t_wintweak_ui_btn_open_defender"), false) {
				m.LaunchWinQuickTool(tool)
			}
		}
	})
}

func (m *Module) renderWinTweakCard(c *ui.Context, p uikit.Palette, spec wintweak.TweakSpec) {
	st, hasState := m.wtWS.Report.States[spec.ID]
	if !hasState || st.CurrentValue == "" {
		st.CurrentValue = spec.DefaultValue
		st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
		if !hasState {
			st.Supported = true
		}
	}
	unsupported := !st.Supported
	expanded := m.wtWS.Expanded[spec.ID]

	riskBg, riskFg := p.SuccessSoft, p.Success
	switch spec.Risk {
	case wintweak.RiskMedium:
		riskBg, riskFg = p.WarningSoft, p.Warning
	case wintweak.RiskHigh:
		riskBg, riskFg = p.DangerSoft, p.Danger
	}

	titleCol := p.Text
	subCol := p.TextSecondary
	if unsupported {
		titleCol = p.TextMuted
		subCol = p.TextMuted
	}

	card := ui.Column(c.Key("wt-card-"+spec.ID)).FillWidth().Padding(10, 13).Gap(7)
	if unsupported {
		card.Radius(p.CardRadius).Background(p.SurfaceSub).Border(1, p.Divider).Opacity(0.68)
	} else {
		uikit.StyleCard(card, p, st.Modified, false)
	}
	card.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
			// 左侧标题、标签与简介
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, spec.Title).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(titleCol)
					if unsupported {
						uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_wintweak_ui_req_unsupported_os"))
					} else {
						uikit.RenderTinyTag(c, p, riskBg, riskFg, wintweak.RiskLabel(spec.Risk))
						if spec.Recommended {
							uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_wintweak_ui_badge_recommended"))
						}
						if st.Modified {
							uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_wintweak_ui_badge_modified"))
						}
						if spec.Scope == wintweak.ScopeMachine {
							uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, wintweak.ScopeLabel(spec.Scope))
						}
						if spec.Effect != wintweak.EffectInstant {
							uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, wintweak.EffectLabel(spec.Effect))
						}
					}
				})
				ui.Text(c, spec.Subtitle).FontSize(p.FS(11.5)).TextColor(subCol)
			})

			// 右侧操作分段按钮与展开详情（低版本系统置灰不可点击并明确标注所需版本；执行中显示即时 Loading）
			ui.Row(c).Gap(5).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				if unsupported {
					ui.Row(c).MinHeight(25).Padding(3, 10).Radius(p.ChipRadius).
						Background(p.Canvas).Border(1, p.Divider).AlignItems(ui.Center).Gap(5).Shrink(0).Children(func() {
						ui.Text(c, wintweak.MinBuildLabel(spec.MinBuild)).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(p.TextMuted).SingleLine()
					})
				} else if m.wtWS.Busy && m.wtWS.BusySpecID == spec.ID {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_applying"))
				} else {
					for _, opt := range spec.Options {
						active := st.CurrentValue == opt.Value
						if uikit.RenderToggleChip(c, p, "wto-"+spec.ID+"-"+opt.Value, opt.Label, active) {
							if !active {
								m.RequestApplyWinTweakSingle(spec, opt.Value)
							}
						}
					}
					if st.Modified {
						if uikit.RenderIconButton(c, p, "wtr-"+spec.ID, uikit.IconHistory, i18n.T("t_wintweak_ui_btn_reset_default"), false) {
							m.RequestApplyWinTweakSingle(spec, spec.DefaultValue)
						}
					}
				}
				insIcon := uikit.IconChevronRight
				insTip := i18n.T("t_wintweak_ui_btn_inspect")
				if expanded {
					insIcon = uikit.IconChevronDown
					insTip = i18n.T("t_wintweak_ui_btn_hide_inspect")
				}
				if uikit.RenderIconButton(c, p, "wti-"+spec.ID, insIcon, insTip, expanded) {
					if m.wtWS.Expanded == nil {
						m.wtWS.Expanded = map[string]bool{}
					}
					m.wtWS.Expanded[spec.ID] = !expanded
				}
			})
		})

		// 展开区：详细说明、避坑警告、精确底层注册表/命令路径
		if expanded {
			ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(8).Background(p.SurfaceSub).Children(func() {
				ui.Text(c, spec.Description).FontSize(p.FS(11.5)).TextColor(p.Text)
				if spec.Warning != "" {
					ui.Row(c).FillWidth().Padding(6, 9).Gap(7).Radius(6).Background(p.WarningSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Warning).Shrink(0)
						ui.Text(c, spec.Warning).FontSize(p.FS(11)).TextColor(p.Warning).Grow(1)
					})
				}
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_wintweak_ui_inspect_reg")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, spec.InspectSummary).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Grow(1).SingleLine()
					uikit.RenderCopyIconButton(c, p, "wtcp-"+spec.ID, spec.Title, spec.InspectSummary, m.copyText)
				})
				if spec.SourceRef != "" {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, i18n.T("t_wintweak_ui_inspect_source")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
						ui.Text(c, spec.SourceRef).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
					})
				}
			})
		}
	})
}

func (m *Module) renderWinTweakAppsTab(c *ui.Context, p uikit.Palette, q string) {
	lq := strings.ToLower(q)
	appxList := m.wtWS.Report.AppX
	if len(appxList) == 0 {
		appxList = wintweak.AppXCatalog()
	}
	swList := m.wtWS.Report.Software
	if len(swList) == 0 {
		swList = wintweak.CuratedSoftwareCatalog()
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(12).Padding(0, 2, 16, 0).Children(func() {
			// 一、预装应用 (AppX) 清理
			ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
				ui.Icon(c, uikit.IconTrash).Size(14, 14).TextColor(p.Warning).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_appx_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Spacer(c)
				if uikit.RenderToggleChip(c, p, "wt-appx-prov", i18n.T("t_wintweak_ui_appx_include_prov"), m.wtWS.AppXIncludeProv) {
					m.wtWS.AppXIncludeProv = !m.wtWS.AppXIncludeProv
				}
			})

			var filteredAppX []wintweak.AppXApp
			for _, app := range appxList {
				if lq != "" {
					hay := strings.ToLower(app.Name + " " + app.PackagePattern + " " + app.Description + " " + app.WingetID)
					if !strings.Contains(hay, lq) {
						continue
					}
				}
				filteredAppX = append(filteredAppX, app)
			}

			for i := 0; i < len(filteredAppX); i += 2 {
				ui.Row(c).Gap(9).FillWidth().AlignItems(ui.Stretch).Children(func() {
					m.renderAppXCard(c, p, filteredAppX[i])
					if i+1 < len(filteredAppX) {
						m.renderAppXCard(c, p, filteredAppX[i+1])
					} else {
						ui.Box(c).Grow(1)
					}
				})
			}

			// 二、精选纯净装机与开发者软件 (WinGet)
			ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				ui.Icon(c, uikit.IconPackage).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_sw_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			})

			var filteredSW []wintweak.CuratedSoftware
			for _, sw := range swList {
				if lq != "" {
					hay := strings.ToLower(sw.Name + " " + sw.WingetID + " " + sw.Description + " " + sw.Category)
					if !strings.Contains(hay, lq) {
						continue
					}
				}
				filteredSW = append(filteredSW, sw)
			}

			for i := 0; i < len(filteredSW); i += 2 {
				ui.Row(c).Gap(9).FillWidth().AlignItems(ui.Stretch).Children(func() {
					m.renderCuratedSoftwareCard(c, p, filteredSW[i])
					if i+1 < len(filteredSW) {
						m.renderCuratedSoftwareCard(c, p, filteredSW[i+1])
					} else {
						ui.Box(c).Grow(1)
					}
				})
			}
		})
	})
}

func (m *Module) renderAppXCard(c *ui.Context, p uikit.Palette, app wintweak.AppXApp) {
	card := ui.Column(c.Key("wt-appx-"+app.ID)).Grow(1).MinWidth(0).Padding(10, 12).Gap(5)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, app.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if app.Protected {
				uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_wintweak_ui_appx_protected"))
			} else if app.SafeToRemove {
				uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_appx_safe_tag"))
			}
			if app.Installed {
				uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_appx_installed"))
			} else {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_wintweak_ui_appx_not_installed"))
			}
		})
		ui.Text(c, app.Description).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1)
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, app.PackagePattern).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Grow(1).SingleLine()
			if app.Installed && !app.Protected {
				if uikit.RenderDangerAction(c, p, "wt-appx-rm-"+app.ID, uikit.IconTrash, i18n.T("t_wintweak_ui_appx_uninstall")) {
					m.RunAppXActionInTerminal(app, false)
				}
			} else if !app.Installed && app.WingetID != "" {
				if uikit.RenderPillButton(c, p, "wt-appx-add-"+app.ID, uikit.IconDownload, i18n.T("t_wintweak_ui_appx_reinstall"), false) {
					m.RunAppXActionInTerminal(app, true)
				}
			}
		})
	})
}

func (m *Module) renderCuratedSoftwareCard(c *ui.Context, p uikit.Palette, sw wintweak.CuratedSoftware) {
	card := ui.Column(c.Key("wt-sw-"+sw.ID)).Grow(1).MinWidth(0).Padding(10, 12).Gap(5)
	uikit.StyleCard(card, p, sw.Installed, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, sw.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if sw.Installed {
				lbl := i18n.T("t_wintweak_ui_appx_installed")
				if sw.Version != "" {
					lbl += " " + sw.Version
				}
				uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, lbl)
			}
		})
		ui.Text(c, sw.Description).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1)
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, sw.WingetID).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Grow(1).SingleLine()
			uikit.RenderCopyIconButton(c, p, "wtsw-cp-"+sw.ID, sw.Name, wintweak.SoftwareInstallCommand(sw), m.copyText)
			if sw.Installed {
				if uikit.RenderPillButton(c, p, "wtsw-un-"+sw.ID, uikit.IconTrash, i18n.T("t_wintweak_ui_sw_uninstall"), false) {
					m.RunSoftwareActionInTerminal(sw, false)
				}
			} else {
				if uikit.RenderPrimaryAction(c, p, "wtsw-in-"+sw.ID, uikit.IconDownload, i18n.T("t_wintweak_ui_sw_install")) {
					m.RunSoftwareActionInTerminal(sw, true)
				}
			}
		})
	})
}

func (m *Module) renderWinTweakToolsAndSnapshotsTab(c *ui.Context, p uikit.Palette, q string) {
	lq := strings.ToLower(q)
	cleanups := wintweak.CleanupActions()
	tools := wintweak.QuickTools()

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(12).Padding(0, 2, 16, 0).Children(func() {
			// 一、Dism++ 风格安全空间回收与组件瘦身
			ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
				ui.Icon(c, uikit.IconSparkle).Size(14, 14).TextColor(p.Cyan).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_cleanup_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			})
			for _, act := range cleanups {
				if lq != "" && !strings.Contains(strings.ToLower(act.Name+" "+act.Subtitle+" "+act.Description+" "+act.Command), lq) {
					continue
				}
				m.renderCleanupActionCard(c, p, act)
			}

			// 二、经典系统面板与常用维护入口
			ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Padding(6, 0, 0, 0).Children(func() {
				ui.Icon(c, uikit.IconSettings).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_quicktools_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Spacer(c)
				dnsLbl := i18n.T("t_wintweak_ui_btn_flush_dns")
				if m.wtWS.Busy && m.wtWS.BusyToolID == "flush_dns" {
					dnsLbl = i18n.T("t_wintweak_ui_btn_running")
				}
				if uikit.RenderPillButton(c, p, "wt-m-dns", uikit.IconNetwork, dnsLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "flush_dns") {
					m.RunFlushDNSAsync()
				}
				icoLbl := i18n.T("t_wintweak_ui_btn_refresh_icon")
				if m.wtWS.Busy && m.wtWS.BusyToolID == "refresh_icon" {
					icoLbl = i18n.T("t_wintweak_ui_btn_running")
				}
				if uikit.RenderPillButton(c, p, "wt-m-icon", uikit.IconRefresh, icoLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "refresh_icon") {
					m.RunRefreshIconCacheAsync()
				}
				if uikit.RenderPillButton(c, p, "wt-m-hosts", uikit.IconEdit, i18n.T("t_wintweak_ui_btn_edit_hosts"), false) {
					m.OpenWinHostsFile()
				}
			})

			var filteredTools []wintweak.QuickTool
			for _, t := range tools {
				if lq != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Description+" "+t.Command), lq) {
					continue
				}
				filteredTools = append(filteredTools, t)
			}
			for i := 0; i < len(filteredTools); i += 3 {
				ui.Row(c).Gap(8).FillWidth().AlignItems(ui.Stretch).Children(func() {
					for j := 0; j < 3; j++ {
						if i+j < len(filteredTools) {
							m.renderQuickToolCard(c, p, filteredTools[i+j])
						} else {
							ui.Box(c).Grow(1)
						}
					}
				})
			}

			// 三、本机调优快照与一键回退
			ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				ui.Icon(c, uikit.IconHistory).Size(14, 14).TextColor(p.Success).Shrink(0)
				ui.Text(c, i18n.T("t_wintweak_ui_snapshots_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
				if uikit.RenderPillButton(c, p, "wt-go-history", uikit.IconHistory, i18n.T("t_wintweak_ui_snapshots_open_history"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleHistory, "wintweak")
					}
				}
			})

			if len(m.wtWS.Snapshots) == 0 {
				ui.Row(c).FillWidth().Padding(14).Radius(10).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconHistory).Size(16, 16).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, i18n.T("t_wintweak_ui_snapshots_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				})
			} else {
				for _, sn := range m.wtWS.Snapshots {
					m.renderWinTweakSnapshotRow(c, p, sn)
				}
			}
		})
	})
}

func (m *Module) renderCleanupActionCard(c *ui.Context, p uikit.Palette, act wintweak.CleanupAction) {
	riskBg, riskFg := p.SuccessSoft, p.Success
	if act.Risk == wintweak.RiskMedium {
		riskBg, riskFg = p.WarningSoft, p.Warning
	}
	card := ui.Column(c.Key("wt-cln-"+act.ID)).FillWidth().Padding(10, 13).Gap(5)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, act.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderTinyTag(c, p, riskBg, riskFg, wintweak.RiskLabel(act.Risk))
					if act.NeedsAdmin {
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, wintweak.ScopeLabel(wintweak.ScopeMachine))
					}
				})
				ui.Text(c, act.Subtitle).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
			uikit.RenderCopyIconButton(c, p, "wtcln-cp-"+act.ID, act.Name, act.Command, m.copyText)
			if uikit.RenderPillButton(c, p, "wtcln-run-"+act.ID, uikit.IconTerminal, i18n.T("t_wintweak_ui_cleanup_run"), true) {
				m.RunCleanupActionInTerminal(act)
			}
		})
		ui.Box(c).FillWidth().Padding(5, 8).Radius(6).Background(p.CodeBg).Children(func() {
			ui.Text(c, act.Command).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).SingleLine()
		})
		if act.Warning != "" {
			ui.Text(c, act.Warning).FontSize(p.FS(11)).TextColor(p.Warning)
		}
	})
}

func (m *Module) renderQuickToolCard(c *ui.Context, p uikit.Palette, tool wintweak.QuickTool) {
	btn := ui.ButtonBase(c.Key("wt-qt-"+tool.ID)).Grow(1).MinWidth(0).Padding(9, 11).Radius(9).
		Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(tool.Name)
	if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	btn.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
				ui.Text(c, tool.Name).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
				if tool.NeedsAdmin {
					uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, "UAC")
				}
			})
			ui.Text(c, tool.Description).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
		})
		ui.Icon(c, uikit.IconExternalLink).Size(12.5, 12.5).TextColor(p.TextMuted).Shrink(0)
	})
	if btn.Clicked() {
		m.LaunchWinQuickTool(tool)
	}
}

func (m *Module) renderWinTweakSnapshotRow(c *ui.Context, p uikit.Palette, sn wintweak.SnapshotEntry) {
	card := ui.Column(c.Key("wt-snap-"+sn.Meta.ID)).FillWidth().Padding(10, 13).Gap(6)
	uikit.StyleCard(card, p, sn.Meta.IsBaseline, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, sn.ActionTitle).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					if sn.Meta.IsBaseline {
						uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_snapshots_baseline_badge"))
					}
					if sn.ChangeCount > 0 {
						uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_wintweak_ui_count_items", i18n.Args{"count": sn.ChangeCount}))
					}
				})
				ui.Text(c, m.formatDateTimeWithTZ(sn.Meta.CreatedAt)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			})
			if m.wtWS.Busy && m.wtWS.BusySnapID == sn.Meta.ID {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_rolling_back"))
			} else if uikit.RenderPrimaryAction(c, p, "wt-rb-"+sn.Meta.ID, uikit.IconHistory, i18n.T("t_wintweak_ui_snapshots_rollback")) {
				m.RequestRollbackWinTweakSnapshot(sn)
			}
		})
		if strings.TrimSpace(sn.DiffPreview) != "" {
			ui.Column(c).FillWidth().Padding(6, 9).Gap(2).Radius(7).Background(p.CodeBg).Children(func() {
				lines := strings.Split(strings.TrimSpace(sn.DiffPreview), "\n")
				maxShow := 4
				for idx, line := range lines {
					if idx >= maxShow {
						ui.Textf(c, "... (+%d)", len(lines)-maxShow).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted)
						break
					}
					fg := p.TextSecondary
					if strings.HasPrefix(line, "+") {
						fg = p.Success
					} else if strings.HasPrefix(line, "-") {
						fg = p.Danger
					}
					ui.Text(c, line).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(fg).SingleLine()
				}
			})
		}
	})
}

func (m *Module) renderWinTweakLoadingBanner(c *ui.Context, p uikit.Palette) {
	label := m.wtWS.BusyLabel
	bg, border, fg := p.WarningSoft, p.Warning.Alpha(0.38), p.Warning
	if label == "" {
		if m.wtWS.Scanning {
			label = i18n.T("t_wintweak_ui_busy_scanning_detail")
			bg, border, fg = p.AccentSoft, p.AccentBorder, p.Accent
		} else {
			label = i18n.T("t_wintweak_ui_busy")
		}
	}

	// 平滑循环进度指示条（60fps 驱动，清晰反馈后台扫描或 UAC 提权执行进行中）
	phase := float32(c.Now().UnixMilli()%1400) / 1400.0
	bar := ui.Row(c.Key("wt-loading-banner")).FillWidth().Height(32).Shrink(0).Padding(0, 12).Gap(10).
		Radius(9).Background(bg).Border(1, border).AlignItems(ui.Center)
	_ = bar.Animate("wt-load-pulse", phase, 160*time.Millisecond)
	bar.Children(func() {
		ui.Box(c).Size(7, 7).Radius(99).Background(fg).Shrink(0)
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(fg).Grow(1).SingleLine()

		const trackW = float32(124)
		const thumbW = float32(42)
		offset := phase * (trackW - thumbW)
		ui.Box(c).Width(trackW).Height(6).Radius(99).Background(p.Card).Border(1, border).Clip().Shrink(0).Children(func() {
			ui.Box(c).Width(thumbW).FillHeight().Margin(0, 0, 0, offset).Radius(99).Background(fg)
		})
	})
}
