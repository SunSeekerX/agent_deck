package ui

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/win_tweak"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func wtSelectionSig(sel *uistore.SelectionSet) uint64 {
	if sel == nil || sel.Count() == 0 {
		return 0
	}
	h := fnv.New64a()
	for _, id := range sel.IDs() {
		_, _ = h.Write([]byte(id))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

func wtBoolMapSig(mp map[string]bool) uint64 {
	if len(mp) == 0 {
		return 0
	}
	var acc uint64
	for k, v := range mp {
		if !v {
			continue
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(k))
		acc ^= h.Sum64() + 0x9e3779b97f4a7c15
	}
	return acc
}

func wtActiveAccentFG(p uikit.Palette) s.Color {
	if p.AccentActiveFG.A > 0 {
		return p.AccentActiveFG
	}
	return p.Accent
}

func (m *Module) currentWinTweakQuery() string {
	if m.host != nil && m.host.ActiveModule() == host.ModuleWinTweak {
		return strings.TrimSpace(m.host.Query())
	}
	return ""
}

type wtHeaderKey struct {
	rev           uint64
	scanning      bool
	busy          bool
	busyTool      string
	busyLabel     string
	pendingEffect wintweak.EffectTiming
	isAdmin       bool
	elapsedMs     int64
	modCnt        int
	totalCnt      int
	snapCnt       int
	ucpdDisabled  bool
	defPresent    bool
	defRealtime   bool
	locale        string
}

type wtTabSlotKey struct {
	tab           int
	searchActive  bool
	scanningEmpty bool
	locale        string
}

type wtBodyKey struct {
	rev          uint64
	query        string
	riskFilter   string
	appxCat      string
	appxProv     bool
	expandedSig  uint64
	selTweaksSig uint64
	selAppXSig   uint64
	selSWSig     uint64
	busy         bool
	busySpec     string
	busyPreset   string
	busySnap     string
	busyTool     string
	modCnt         int
	totalCnt       int
	snapCnt        int
	imeLoaded      bool
	imeLoading     bool
	imeBusy        bool
	imeSupported   bool
	imeHasExtra    bool
	imeReason      string
	imeSnap        string
	imeDetectedCnt int
	imeWinOvLock   bool
	imeErr         string
	locale         string
}

func (m *Module) wtBodyStateKey(trackQuery bool) wtBodyKey {
	m.bodyRev.Track()
	q := ""
	if trackQuery {
		uikit.TrackQuery()
		q = m.currentWinTweakQuery()
	}
	modCnt, totalCnt := m.countModifiedWinTweaks()
	st := m.ensureSysOpsUI()
	imeDetCnt := len(st.IMEState.DetectedLangTags) + len(st.IMEState.DetectedPreloadIDs) + len(st.IMEState.DetectedCTFLangIDs)
	return wtBodyKey{
		rev:            m.bodyRev.Peek(),
		query:          q,
		riskFilter:     m.wtWS.RiskFilter,
		appxCat:        m.wtWS.AppXCatFilter,
		appxProv:       m.wtWS.AppXIncludeProv,
		expandedSig:    wtBoolMapSig(m.wtWS.Expanded),
		selTweaksSig:   wtSelectionSig(&m.wtWS.SelectedTweaks),
		selAppXSig:     wtSelectionSig(&m.wtWS.SelectedAppX),
		selSWSig:       wtSelectionSig(&m.wtWS.SelectedSoftware),
		busy:           m.wtWS.Busy,
		busySpec:       m.wtWS.BusySpecID,
		busyPreset:     m.wtWS.BusyPresetID,
		busySnap:       m.wtWS.BusySnapID,
		busyTool:       m.wtWS.BusyToolID,
		modCnt:         modCnt,
		totalCnt:       totalCnt,
		snapCnt:        len(m.wtWS.Snapshots),
		imeLoaded:      st.IMELoaded,
		imeLoading:     st.IMELoading,
		imeBusy:        st.IMEBusy,
		imeSupported:   st.IMEState.Supported,
		imeHasExtra:    st.IMEState.HasExtraTraditional,
		imeReason:      st.IMEState.UnsupportedReason,
		imeSnap:        st.IMELastSnapPath,
		imeDetectedCnt: imeDetCnt,
		imeWinOvLock:   st.IMEState.HasWinUIOverrideLock,
		imeErr:         st.IMEState.Error,
		locale:         i18n.Active(),
	}
}

func (m *Module) renderWinTweakModule(p uikit.Palette) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(10, 16), s.Gap(9)).Children(func() {
		// 1-3. 顶部态势横幅、进度横幅、待生效提示条与 4 枚 KPI 概览卡（仅在 headerRev 变更时更新）
		ui.DynamicOn(func() wtHeaderKey {
			m.headerRev.Track()
			rep := m.wtWS.Report
			sys := rep.System
			modCnt, totalCnt := m.countModifiedWinTweaks()
			return wtHeaderKey{
				rev:           m.headerRev.Peek(),
				scanning:      m.wtWS.Scanning,
				busy:          m.wtWS.Busy,
				busyTool:      m.wtWS.BusyToolID,
				busyLabel:     m.wtWS.BusyLabel,
				pendingEffect: m.wtWS.PendingEffect,
				isAdmin:       sys.IsAdmin,
				elapsedMs:     rep.ElapsedMs,
				modCnt:        modCnt,
				totalCnt:      totalCnt,
				snapCnt:       len(m.wtWS.Snapshots),
				ucpdDisabled:  sys.UCPDServiceDisabled,
				defPresent:    sys.DefenderPresent,
				defRealtime:   sys.DefenderRealtime,
				locale:        i18n.Active(),
			}
		}, func(_ wtHeaderKey) {
			rep := m.wtWS.Report
			sys := rep.System
			modCnt, totalCnt := m.countModifiedWinTweaks()

			// 1. 顶部系统态势与高频运维横幅
			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(10), s.Radius(11), s.Align(s.Center), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_wintweak_ui_title")).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						if m.wtWS.Busy {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_busy"))
						} else if m.wtWS.Scanning {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_wintweak_ui_scanning"))
						} else if totalCnt > 0 {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_wintweak_ui_scanned_ms", i18n.Args{"ms": rep.ElapsedMs}))
						}
						if sys.IsAdmin {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_admin_ready"))
						} else {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_wintweak_ui_user_mode"))
						}
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						osTxt := strings.TrimSpace(sys.OSName + " " + sys.DisplayVersion)
						if sys.FullBuild != "" {
							osTxt += " · Build " + sys.FullBuild
						}
						if osTxt != "" {
							ui.Text(osTxt).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true))
						}
					})
				})
				ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
					scanLbl := i18n.T("t_sysops_start_btn_refresh")
					if m.wtWS.Scanning {
						scanLbl = i18n.T("t_wintweak_ui_btn_scanning")
					}
					uikit.RenderPillButton(p, "wt-rescan", uikit.IconRefresh, scanLbl, m.wtWS.Scanning, func() {
						m.ScanWinTweakAsync(true)
					})
					if !sys.IsAdmin {
						uikit.RenderPillButton(p, "wt-relaunch-admin", uikit.IconShield, i18n.T("t_wintweak_ui_btn_relaunch_admin"), false, func() {
							m.RequestRelaunchAdmin()
						})
					}
					expLbl := i18n.T("t_wintweak_ui_btn_restart_explorer")
					if m.wtWS.Busy && m.wtWS.BusyToolID == "restart_explorer" {
						expLbl = i18n.T("t_wintweak_ui_btn_running")
					}
					uikit.RenderPillButton(p, "wt-restart-exp", uikit.IconRefresh, expLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "restart_explorer", func() {
						m.RequestRestartExplorer()
					})
					if tool, ok := wintweak.FindQuickTool("defender_ui"); ok {
						uikit.RenderPillButton(p, "wt-open-def", uikit.IconShield, i18n.T("t_wintweak_ui_btn_open_defender"), false, func() {
							m.LaunchWinQuickTool(tool)
						})
					}
					if totalCnt > 0 {
						uikit.RenderPillButton(p, "wt-copy-rep", uikit.IconCopy, i18n.T("t_wintweak_ui_btn_copy_report"), false, func() {
							m.copyText(i18n.T("t_wintweak_ui_btn_copy_report"), wintweak.FormatSystemReport(rep))
						})
					}
				})
			})

			// 1.5 实时操作/扫描动态 Loading 进度横幅
			if m.wtWS.Scanning || m.wtWS.Busy {
				m.renderWinTweakLoadingBanner(p)
			}

			// 2. 待生效操作提示条
			if m.wtWS.PendingEffect != "" {
				msgKey := "t_wintweak_ui_effect_banner_explorer"
				if m.wtWS.PendingEffect == wintweak.EffectReboot {
					msgKey = "t_wintweak_ui_effect_banner_reboot"
				} else if m.wtWS.PendingEffect == wintweak.EffectSignOut {
					msgKey = "t_wintweak_ui_effect_banner_signout"
				}
				ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(8), s.Radius(9), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T(msgKey)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1))
					if m.wtWS.PendingEffect == wintweak.EffectExplorer {
						uikit.RenderPrimaryAction(p, "wt-banner-exp", uikit.IconRefresh, i18n.T("t_wintweak_ui_btn_restart_explorer"), func() {
							m.RequestRestartExplorer()
						})
					}
					uikit.RenderPillButton(p, "wt-banner-dismiss", uikit.IconClose, i18n.T("t_wintweak_ui_btn_dismiss"), false, func() {
						m.wtWS.PendingEffect = ""
						m.headerRev.Bump()
					})
				})
			}

			// 3. 顶部 4 枚精简态势 KPI 概览卡
			ui.Row().Style(s.Gap(9), s.NoShrink(true)).Children(func() {
				uikit.RenderMetricTile(p,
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
				uikit.RenderMetricTile(p,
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
				uikit.RenderMetricTile(p,
					i18n.T("t_wintweak_ui_kpi_defender"),
					defVal,
					uikit.TruncateText(sys.DefenderStatusLabel, 24),
					defCol,
				)
				uikit.RenderMetricTile(p,
					i18n.T("t_wintweak_ui_kpi_snapshots"),
					i18n.Tf("t_wintweak_ui_kpi_snapshots_val", i18n.Args{"count": len(m.wtWS.Snapshots)}),
					i18n.T("t_wintweak_ui_kpi_snapshots_sub"),
					p.Success,
				)
			})
		})

		// 4. 八大子页签导航条（永久挂载一次，仅切换高亮状态色）
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
			tabs := []struct {
				idx      int
				labelKey string
				icon     *ui.SVG
			}{
				{winTweakTabOverview, "t_wintweak_ui_tab_overview", uikit.IconSparkle},
				{winTweakTabAdvisor, "t_winopt_tab_advisor", uikit.IconMonitor},
				{winTweakTabUI, "t_wintweak_ui_tab_ui", uikit.IconLayers},
				{winTweakTabPrivacy, "t_wintweak_ui_tab_privacy", uikit.IconShield},
				{winTweakTabSystem, "t_wintweak_ui_tab_system", uikit.IconSliders},
				{winTweakTabApps, "t_wintweak_ui_tab_apps", uikit.IconPackage},
				{winTweakTabTools, "t_wintweak_ui_tab_tools", uikit.IconHistory},
				{winTweakTabDefender, "t_sysops_wt_tab_defender", uikit.IconShield},
				{winTweakTabStartup, "t_sysops_wt_tab_startup", uikit.IconPlay},
			}
			activeFG := wtActiveAccentFG(p)
			for _, tb := range tabs {
				tabIdx := tb.idx
				lblKey := tb.labelKey
				ico := tb.icon
				btn := ui.ButtonBase().Key(fmt.Sprintf("pb-wt-tab-%d", tabIdx)).Style(
					s.MinHeight(28),
					s.Padding(4, 10),
					s.Radius(p.ControlRadius),
					s.Align(s.Center),
					s.Gap(5),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						m.tabRev.Track()
						if m.wtWS.Tab == tabIdx {
							return p.AccentSoft
						}
						return p.Card
					}),
					s.BorderColor(func() s.Color {
						m.tabRev.Track()
						if m.wtWS.Tab == tabIdx {
							return p.AccentBorder
						}
						return p.Border
					}),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
				).Label(i18n.T(lblKey))
				btn.Children(func() {
					fg := func() s.Color {
						m.tabRev.Track()
						if m.wtWS.Tab == tabIdx {
							return activeFG
						}
						return p.TextSecondary
					}
					if ico != nil {
						ui.Icon(ico).Style(uikit.SizeAttr(13, 13), s.TextColor(fg), s.NoShrink(true))
					}
					ui.Text(func() string {
						m.tabRev.Track()
						return i18n.T(lblKey)
					}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
				})
				btn.OnClick(m.tabRev.Action(func() {
					m.wtWS.Tab = tabIdx
					if tabIdx == winTweakTabDefender {
						m.ensureDefenderExclusionsLoaded()
					} else if tabIdx == winTweakTabStartup {
						m.ensureStartupItemsLoaded()
					} else if tabIdx == winTweakTabAdvisor {
						m.ensureAdvisorLoaded()
					}
				}))
			}
		})

		ui.Show(func() bool {
			m.headerRev.Track()
			return m.wtWS.Report.ScanError != ""
		}, func() {
			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(func() string {
					m.headerRev.Track()
					return m.wtWS.Report.ScanError
				}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
			})
		})

		// 5. 页签内容槽：按页签/搜索模式切换挂载，各页签 ScrollView 永不因内部交互重建
		ui.DynamicOn(func() wtTabSlotKey {
			m.tabRev.Track()
			m.headerRev.Track()
			uikit.TrackQuery()
			_, totalCnt := m.countModifiedWinTweaks()
			q := m.currentWinTweakQuery()
			return wtTabSlotKey{
				tab:           m.wtWS.Tab,
				searchActive:  q != "" && m.wtWS.Tab <= winTweakTabSystem,
				scanningEmpty: m.wtWS.Scanning && totalCnt == 0,
				locale:        i18n.Active(),
			}
		}, func(k wtTabSlotKey) {
			if k.scanningEmpty {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(30, 30), s.TextColor(p.Accent))
					ui.Text(i18n.T("t_wintweak_ui_scanning")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					ui.Text(i18n.T("t_wintweak_ui_busy_scanning_detail")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}
			if k.searchActive {
				m.renderWinTweakGlobalSearch(p)
				return
			}
			switch k.tab {
			case winTweakTabOverview:
				m.renderWinTweakOverviewTab(p)
			case winTweakTabUI:
				m.renderWinTweakCategoryTab(p, []wintweak.Category{wintweak.CatExplorer, wintweak.CatTaskbar}, false)
			case winTweakTabPrivacy:
				m.renderWinTweakCategoryTab(p, []wintweak.Category{wintweak.CatPrivacy, wintweak.CatAIUpdate}, false)
			case winTweakTabSystem:
				m.renderWinTweakCategoryTab(p, []wintweak.Category{wintweak.CatDevPerf, wintweak.CatAdvanced}, true)
			case winTweakTabApps:
				m.renderWinTweakAppsTab(p)
			case winTweakTabDefender:
				m.renderWinTweakDefenderTab(p)
			case winTweakTabStartup:
				m.renderWinTweakStartupTab(p)
			case winTweakTabAdvisor:
				m.renderWinTweakAdvisorTab(p)
			default:
				m.renderWinTweakToolsAndSnapshotsTab(p)
			}
		})
	})
}

func (m *Module) renderWinTweakOverviewTab(p uikit.Palette) {
	ui.ScrollView().Key("wt-scroll-overview").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(12), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() wtBodyKey {
				return m.wtBodyStateKey(false)
			}, func(_ wtBodyKey) {
				presets := wintweak.Presets()
				sys := m.wtWS.Report.System

				// 一、一键场景预设（2x2 卡片网格）
				ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
					ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_wintweak_ui_presets_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				})

				for i := 0; i < len(presets); i += 2 {
					ui.Row().Style(s.Gap(10), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
						m.renderWinTweakPresetCard(p, presets[i])
						if i+1 < len(presets) {
							m.renderWinTweakPresetCard(p, presets[i+1])
						} else {
							ui.Box().Style(s.Grow(1))
						}
					})
				}

				// 二、本机软硬件与安全态势卡片
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
						ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Cyan), s.NoShrink(true))
						ui.Text(i18n.T("t_wintweak_ui_hw_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderPillButton(p, "wt-hw-copy", uikit.IconCopy, i18n.T("t_wintweak_ui_btn_copy_report"), false, func() {
							m.copyText(i18n.T("t_wintweak_ui_btn_copy_report"), wintweak.FormatSystemReport(m.wtWS.Report))
						})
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
						ui.Row().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
							m.renderWinTweakKVCell(p, kvPairs[i][0], kvPairs[i][1])
							if i+1 < len(kvPairs) {
								m.renderWinTweakKVCell(p, kvPairs[i+1][0], kvPairs[i+1][1])
							}
						})
					}
				})

				// 三、快捷精选推荐开关（开发者与日常体验最常用 6 项）
				quickIDs := []string{
					"classic_context_menu", "show_file_ext", "taskbar_end_task",
					"disable_bing_web_search", "enable_long_paths", "disable_ucpd",
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
					ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_wintweak_ui_quick_section_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				})
				for _, id := range quickIDs {
					if spec, ok := wintweak.FindSpec(id); ok {
						m.renderWinTweakCard(p, spec)
					}
				}
			})
		})
	})
}

func (m *Module) renderWinTweakKVCell(p uikit.Palette, k, v string) {

	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Padding(6, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {

		ui.Text(k).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.Width(92), s.NoShrink(true), s.SingleLine(true))

		ui.Text(v).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
	})
}

func (m *Module) renderWinTweakPresetCard(p uikit.Palette, preset wintweak.PresetSpec) {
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

	card := ui.Column().Key("wt-preset-"+preset.ID).Style(s.Grow(1), s.MinWidth(0), s.Padding(12, 14), s.Gap(7))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {

			ui.Text(preset.Title).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			if preset.Badge != "" {
				uikit.RenderBadge(p, badgeBg, badgeFg, preset.Badge)
			}
		})

		ui.Text(preset.Subtitle).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Accent), s.SingleLine(true))

		ui.Text(preset.Description).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			if pending > 0 {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_wintweak_ui_presets_pending", i18n.Args{"count": pending}))
			} else {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_presets_all_done"))
			}
			ui.Spacer()
			isBusyPreset := m.wtWS.Busy && m.wtWS.BusyPresetID == preset.ID
			if isBusyPreset {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_applying"))
			} else if pending > 0 {
				uikit.RenderPrimaryAction(p, "wt-apply-preset-"+preset.ID, uikit.IconSparkle, i18n.T("t_wintweak_ui_presets_apply"), func() {
					m.RequestApplyWinTweakPreset(preset)
				})

			} else {
				uikit.RenderPillButton(p, "wt-apply-preset-"+preset.ID, uikit.IconCheck, i18n.T("t_wintweak_ui_presets_all_done"), false, func() {
					m.RequestApplyWinTweakPreset(preset)
				})

			}
		})
	})
}

func (m *Module) renderWinTweakRiskFilterBar(p uikit.Palette, visibleSupportedIDs []string) {
	modCnt, _ := m.countModifiedWinTweaks()
	ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
		filters := []struct{ id, label string }{
			{"all", i18n.T("t_wintweak_ui_filter_all")},
			{"recommended", i18n.T("t_wintweak_ui_filter_recommended")},
			{"modified", i18n.Tf("t_wintweak_ui_filter_modified", i18n.Args{"count": modCnt})},
			{"low", i18n.T("t_wintweak_ui_filter_low")},
			{"medium", i18n.T("t_wintweak_ui_filter_medium")},
			{"high", i18n.T("t_wintweak_ui_filter_high")},
		}
		for _, f := range filters {
			fid := f.id
			uikit.RenderToggleChip(p, "wtf-"+fid, f.label, m.wtWS.RiskFilter == fid, func() {
				m.wtWS.RiskFilter = fid
				m.bumpBody()
			})
		}
		ui.Spacer()
		uikit.RenderSelectAllChip(p, "wt-tweak-sel-all", &m.wtWS.SelectedTweaks, visibleSupportedIDs)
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

func (m *Module) collectCategoryVisibleIDs(cats []wintweak.Category) []string {
	var ids []string
	for _, cat := range cats {
		for _, spec := range wintweak.Catalog() {
			if spec.Category == cat && m.matchesWinTweakFilter(spec) {
				if st, ok := m.wtWS.Report.States[spec.ID]; !ok || st.Supported {
					ids = append(ids, spec.ID)
				}
			}
		}
	}
	return ids
}

func (m *Module) renderWinTweakCategoryTab(p uikit.Palette, cats []wintweak.Category, includeDefenderCard bool) {
	ui.DynamicOn(func() wtBodyKey {
		return m.wtBodyStateKey(false)
	}, func(_ wtBodyKey) {
		m.renderWinTweakRiskFilterBar(p, m.collectCategoryVisibleIDs(cats))
	})

	ui.ScrollView().Key("wt-scroll-cat").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() wtBodyKey {
				return m.wtBodyStateKey(false)
			}, func(_ wtBodyKey) {
				catalog := wintweak.Catalog()
				type catGroup struct {
					cat   wintweak.Category
					specs []wintweak.TweakSpec
				}
				var groups []catGroup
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
					groups = append(groups, catGroup{cat: cat, specs: group})
				}
				if len(groups) == 0 {
					m.renderWinTweakEmptyState(p)
					return
				}
				for _, g := range groups {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Padding(4, 0, 0, 0)).Children(func() {
						ui.Text(wintweak.CategoryLabel(g.cat)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", len(g.specs)))
					})
					if includeDefenderCard && g.cat == wintweak.CatAdvanced {
						m.renderDefenderReadOnlyCard(p)
					}
					for _, spec := range g.specs {
						m.renderWinTweakCard(p, spec)
					}
				}
			})
		})
	})

	ui.DynamicOn(func() wtBodyKey {
		return m.wtBodyStateKey(false)
	}, func(_ wtBodyKey) {
		m.renderWinTweakSelectionBar(p, "wt-selbar-cat", m.collectCategoryVisibleIDs(cats))
	})
}

func (m *Module) renderWinTweakSelectionBar(p uikit.Palette, key string, visibleSupportedIDs []string) {
	uikit.RenderSelectionBar(p, key, &m.wtWS.SelectedTweaks, visibleSupportedIDs, func() {
		uikit.RenderPrimaryAction(p, key+"-apply-rec", uikit.IconSparkle, i18n.T("t_wintweak_ui_btn_batch_apply_rec"), func() {
			if !m.wtWS.Busy {
				m.RequestApplySelectedWinTweaks(true)
			}
		})

		uikit.RenderPillButton(p, key+"-reset-def", uikit.IconHistory, i18n.T("t_wintweak_ui_btn_batch_reset_def"), false, func() {
			if !m.wtWS.Busy {
				m.RequestApplySelectedWinTweaks(false)
			}
		})
	})
}

func (m *Module) matchGlobalSearchSpecs(q string) ([]wintweak.TweakSpec, []string) {
	lq := strings.ToLower(q)
	var supportedMatches []wintweak.TweakSpec
	var unsupportedMatches []wintweak.TweakSpec
	var visibleSupportedIDs []string
	for _, spec := range wintweak.Catalog() {
		hay := strings.ToLower(spec.ID + " " + spec.Title + " " + spec.Subtitle + " " + spec.Description + " " +
			spec.InspectSummary + " " + spec.SourceRef + " " + wintweak.CategoryLabel(spec.Category))
		if strings.Contains(hay, lq) {
			if st, ok := m.wtWS.Report.States[spec.ID]; ok && !st.Supported {
				unsupportedMatches = append(unsupportedMatches, spec)
			} else {
				supportedMatches = append(supportedMatches, spec)
				visibleSupportedIDs = append(visibleSupportedIDs, spec.ID)
			}
		}
	}
	return append(supportedMatches, unsupportedMatches...), visibleSupportedIDs
}

func (m *Module) renderWinTweakGlobalSearch(p uikit.Palette) {
	ui.DynamicOn(func() wtBodyKey {
		return m.wtBodyStateKey(true)
	}, func(k wtBodyKey) {
		matches, visibleSupportedIDs := m.matchGlobalSearchSpecs(k.query)
		ui.Row().Style(s.Width(s.Fill), s.Padding(7, 12), s.Radius(8), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.Tf("t_wintweak_ui_search_banner", i18n.Args{"query": k.query, "count": len(matches)})).
				Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true))
			uikit.RenderSelectAllChip(p, "wt-search-sel-all", &m.wtWS.SelectedTweaks, visibleSupportedIDs)
			uikit.RenderPillButton(p, "wt-clr-q", uikit.IconClose, i18n.T("t_wintweak_ui_btn_reset_filter"), false, func() {
				if m.host != nil {
					m.host.SetQuery("")
				}
			})
		})
	})

	ui.ScrollView().Key("wt-scroll-search").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(7), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() wtBodyKey {
				return m.wtBodyStateKey(true)
			}, func(k wtBodyKey) {
				matches, _ := m.matchGlobalSearchSpecs(k.query)
				if len(matches) == 0 {
					m.renderWinTweakEmptyState(p)
					return
				}
				for _, spec := range matches {
					m.renderWinTweakCard(p, spec)
				}
			})
		})
	})

	ui.DynamicOn(func() wtBodyKey {
		return m.wtBodyStateKey(true)
	}, func(k wtBodyKey) {
		_, visibleSupportedIDs := m.matchGlobalSearchSpecs(k.query)
		m.renderWinTweakSelectionBar(p, "wt-selbar-search", visibleSupportedIDs)
	})
}

func (m *Module) renderWinTweakEmptyState(p uikit.Palette) {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(36, 0)).Children(func() {
		ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
		ui.Text(i18n.T("t_wintweak_ui_empty_search")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
		uikit.RenderPillButton(p, "wt-empty-reset", uikit.IconRefresh, i18n.T("t_wintweak_ui_btn_reset_filter"), false, func() {
			m.wtWS.RiskFilter = "all"
			m.bumpBody()
			if m.host != nil {
				m.host.SetQuery("")
			}
		})
	})
}

func (m *Module) renderDefenderReadOnlyCard(p uikit.Palette) {
	sys := m.wtWS.Report.System

	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(10), s.Radius(10), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {

		ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(20, 20), s.TextColor(p.Success), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

				ui.Text(i18n.T("t_wintweak_ui_defender_card_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, sys.DefenderStatusLabel)
			})

			ui.Text(i18n.T("t_wintweak_ui_defender_card_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
		})
		if tool, ok := wintweak.FindQuickTool("defender_ui"); ok {
			uikit.RenderPillButton(p, "wt-def-card-open", uikit.IconExternalLink, i18n.T("t_wintweak_ui_btn_open_defender"), false, func() {
				m.LaunchWinQuickTool(tool)
			})

		}
	})
}

func (m *Module) renderWinTweakCard(p uikit.Palette, spec wintweak.TweakSpec) {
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

	checked := !unsupported && m.wtWS.SelectedTweaks.Has(spec.ID)
	card := ui.Column().Key("wt-card-"+spec.ID).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(7))
	if unsupported {
		card.Style(s.Radius(p.CardRadius), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Divider), s.Opacity(0.68))
	} else {
		uikit.StyleCard(card, p, st.Modified || checked, false)
	}
	card.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
			uikit.RenderCheckbox(p, "wt-chk-"+spec.ID, checked, unsupported, spec.Title, func() {
				m.wtWS.SelectedTweaks.Toggle(spec.ID)
				m.bumpBody()
			})

			// 左侧标题、标签与简介
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(spec.Title).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(titleCol))
					if unsupported {
						uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_wintweak_ui_req_unsupported_os"))
					} else {
						uikit.RenderTinyTag(p, riskBg, riskFg, wintweak.RiskLabel(spec.Risk))
						if spec.Recommended {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_wintweak_ui_badge_recommended"))
						}
						if st.Modified {
							uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_wintweak_ui_badge_modified"))
						}
						if spec.Scope == wintweak.ScopeMachine {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, wintweak.ScopeLabel(spec.Scope))
						}
						if spec.Effect != wintweak.EffectInstant {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, wintweak.EffectLabel(spec.Effect))
						}
					}
				})

				ui.Text(spec.Subtitle).Style(s.FontSize(p.FS(11.5)), s.TextColor(subCol))
			})

			// 右侧操作分段按钮与展开详情（低版本系统置灰不可点击并明确标注所需版本；执行中显示即时 Loading）
			ui.Row().Style(s.Gap(5), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {

				if unsupported {
					reasonLbl := wintweak.MinBuildLabel(spec.MinBuild)
					if spec.MaxBuild > 0 && m.wtWS.Report.System.BuildNumber > spec.MaxBuild {
						reasonLbl = wintweak.MaxBuildLabel(spec.MaxBuild)
					} else if spec.RequiresS0 && !m.wtWS.Report.System.SupportsModernStandby {
						reasonLbl = i18n.T("t_wintweak_ui_req_s0_standby")
					}

					ui.Row().Style(s.MinHeight(25), s.Padding(3, 10), s.Radius(p.ChipRadius), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Divider), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {

						ui.Text(reasonLbl).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextMuted), s.SingleLine(true))
					})
				} else if m.wtWS.Busy && m.wtWS.BusySpecID == spec.ID {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_applying"))
				} else {
					for _, opt := range spec.Options {
						active := st.CurrentValue == opt.Value
						uikit.RenderToggleChip(p, "wto-"+spec.ID+"-"+opt.Value, opt.Label, active, func() {
							if !active {
								m.RequestApplyWinTweakSingle(spec, opt.Value)
							}
						})

					}
					if st.Modified {
						uikit.RenderIconButton(p, "wtr-"+spec.ID, uikit.IconHistory, i18n.T("t_wintweak_ui_btn_reset_default"), false, func() {
							m.RequestApplyWinTweakSingle(spec, spec.DefaultValue)
						})

					}
				}
				insIcon := uikit.IconChevronRight
				insTip := i18n.T("t_wintweak_ui_btn_inspect")
				if expanded {
					insIcon = uikit.IconChevronDown
					insTip = i18n.T("t_wintweak_ui_btn_hide_inspect")
				}
				uikit.RenderIconButton(p, "wti-"+spec.ID, insIcon, insTip, expanded, func() {
					if m.wtWS.Expanded == nil {
						m.wtWS.Expanded = map[string]bool{}
					}
					m.wtWS.Expanded[spec.ID] = !expanded
					m.bumpBody()
				})

			})
		})

		// 展开区：详细说明、避坑警告、精确底层注册表/命令路径

		if expanded {

			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {

				ui.Text(spec.Description).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
				if spec.Warning != "" {

					ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(7), s.Radius(6), s.Background(p.WarningSoft), s.Align(s.Center)).Children(func() {

						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))

						ui.Text(spec.Warning).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning), s.Grow(1))
					})
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {

					ui.Text(i18n.T("t_wintweak_ui_inspect_reg")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Text(spec.InspectSummary).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
					uikit.RenderCopyIconButton(p, "wtcp-"+spec.ID, spec.Title, spec.InspectSummary, m.copyText)
				})
				if spec.SourceRef != "" {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {

						ui.Text(i18n.T("t_wintweak_ui_inspect_source")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))

						ui.Text(spec.SourceRef).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
					})
				}
			})
		}
	})
}

func (m *Module) renderWinTweakAppsTab(p uikit.Palette) {
	ui.ScrollView().Key("wt-scroll-apps").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(12), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() wtBodyKey {
				return m.wtBodyStateKey(true)
			}, func(k wtBodyKey) {
				lq := strings.ToLower(k.query)
				appxList := m.wtWS.Report.AppX
				if len(appxList) == 0 {
					appxList = wintweak.AppXCatalog()
				}
				swList := m.wtWS.Report.Software
				if len(swList) == 0 {
					swList = wintweak.CuratedSoftwareCatalog()
				}

				// 一、预装应用 (AppX) 清理与场景预设批量卸载
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(i18n.T("t_wintweak_ui_appx_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					ui.Spacer()
					uikit.RenderToggleChip(p, "wt-appx-prov", i18n.T("t_wintweak_ui_appx_include_prov"), m.wtWS.AppXIncludeProv, func() {
						m.wtWS.AppXIncludeProv = !m.wtWS.AppXIncludeProv
						m.bumpBody()
					})
				})

				// 分类筛选芯片 + 一键场景批量清理按钮
				catFilter := m.wtWS.AppXCatFilter
				if catFilter == "" {
					catFilter = "all"
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					cats := []struct {
						id  string
						key string
					}{
						{"all", "t_wintweak_ui_appx_cat_all"},
						{"installed", "t_wintweak_ui_appx_cat_installed"},
						{"bloat", "t_wintweak_ui_appx_cat_bloat"},
						{"third_party", "t_wintweak_ui_appx_cat_third_party"},
						{"oem", "t_wintweak_ui_appx_cat_oem"},
						{"media", "t_wintweak_ui_appx_cat_media"},
					}
					for _, ct := range cats {
						cid := ct.id
						uikit.RenderToggleChip(p, "wt-appx-cat-"+cid, i18n.T(ct.key), catFilter == cid, func() {
							m.wtWS.AppXCatFilter = cid
							m.bumpBody()
						})
					}
					ui.Spacer()
					for _, pr := range wintweak.BuiltinAppXPresets() {
						matched := wintweak.FilterInstalledAppXForPreset(appxList, pr)
						lbl := i18n.Lookup(pr.LabelKey, pr.Fallback)
						if len(matched) > 0 {
							lbl = fmt.Sprintf("%s (%d)", lbl, len(matched))
						}
						uikit.RenderPillButton(p, "wt-appx-preset-"+pr.ID, uikit.IconTrash, lbl, false, func() {
							m.RunAppXPresetUninstallInTerminal(pr)
						})
					}
				})

				var filteredAppX []wintweak.AppXApp
				var selectableAppXIDs []string
			for _, app := range appxList {
				switch catFilter {
				case "installed":
					if !app.Installed {
						continue
					}
				case "bloat", "third_party", "oem", "media":
					if app.Category != catFilter {
						continue
					}
				}
				if lq != "" {
					hay := strings.ToLower(app.Name + " " + app.PackagePattern + " " + app.Description + " " + app.WingetID + " " + app.Category)
					if !strings.Contains(hay, lq) {
						continue
					}
				}
				filteredAppX = append(filteredAppX, app)
				if !app.Protected {
					selectableAppXIDs = append(selectableAppXIDs, app.ID)
				}
			}

			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				uikit.RenderSelectAllChip(p, "wt-appx-sel-all", &m.wtWS.SelectedAppX, selectableAppXIDs)
			})
			if m.wtWS.SelectedAppX.Count() > 0 {
				rmCnt, addCnt := 0, 0
				for _, a := range appxList {
					if !m.wtWS.SelectedAppX.Has(a.ID) {
						continue
					}
					if a.Installed && !a.Protected {
						rmCnt++
					} else if !a.Installed && strings.TrimSpace(a.WingetID) != "" {
						addCnt++
					}
				}
				uikit.RenderSelectionBar(p, "wt-selbar-appx", &m.wtWS.SelectedAppX, selectableAppXIDs, func() {
					if rmCnt > 0 {
						uikit.RenderDangerAction(p, "wt-appx-batch-rm", uikit.IconTrash, i18n.Tf("t_wintweak_ui_btn_batch_uninstall_n", i18n.Args{"count": rmCnt}), func() {
							m.RunSelectedAppXBatchAction(false)
						})

					}
					if addCnt > 0 {
						uikit.RenderPrimaryAction(p, "wt-appx-batch-add", uikit.IconDownload, i18n.Tf("t_wintweak_ui_btn_batch_reinstall_n", i18n.Args{"count": addCnt}), func() {
							m.RunSelectedAppXBatchAction(true)
						})

					}
				})
			}

			for i := 0; i < len(filteredAppX); i += 2 {
				ui.Row().Style(s.Gap(9), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
					m.renderAppXCard(p, filteredAppX[i])
					if i+1 < len(filteredAppX) {
						m.renderAppXCard(p, filteredAppX[i+1])
					} else {
						ui.Box().Style(s.Grow(1))
					}
				})
			}

			var filteredSW []wintweak.CuratedSoftware
			var visibleSWIDs []string
			for _, sw := range swList {
				if lq != "" {
					hay := strings.ToLower(sw.Name + " " + sw.WingetID + " " + sw.Description + " " + sw.Category)
					if !strings.Contains(hay, lq) {
						continue
					}
				}
				filteredSW = append(filteredSW, sw)
				visibleSWIDs = append(visibleSWIDs, sw.ID)
			}

			// 二、精选纯净装机与开发者软件 (WinGet)
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {

				ui.Icon(uikit.IconPackage).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))

				ui.Text(i18n.T("t_wintweak_ui_sw_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				ui.Spacer()
				uikit.RenderSelectAllChip(p, "wt-sw-sel-all", &m.wtWS.SelectedSoftware, visibleSWIDs)
			})

			if m.wtWS.SelectedSoftware.Count() > 0 {
				inCnt, unCnt := 0, 0
				for _, sw := range swList {
					if !m.wtWS.SelectedSoftware.Has(sw.ID) {
						continue
					}
					if sw.Installed {
						unCnt++
					} else {
						inCnt++
					}
				}
				uikit.RenderSelectionBar(p, "wt-selbar-sw", &m.wtWS.SelectedSoftware, visibleSWIDs, func() {
					if inCnt > 0 {
						uikit.RenderPrimaryAction(p, "wt-sw-batch-in", uikit.IconDownload, i18n.Tf("t_wintweak_ui_btn_batch_install_n", i18n.Args{"count": inCnt}), func() {
							m.RunSelectedSoftwareBatchAction(true)
						})

					}
					if unCnt > 0 {
						uikit.RenderDangerAction(p, "wt-sw-batch-un", uikit.IconTrash, i18n.Tf("t_wintweak_ui_btn_batch_uninstall_n", i18n.Args{"count": unCnt}), func() {
							m.RunSelectedSoftwareBatchAction(false)
						})

					}
				})
			}

			for i := 0; i < len(filteredSW); i += 2 {
				ui.Row().Style(s.Gap(9), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
					m.renderCuratedSoftwareCard(p, filteredSW[i])
					if i+1 < len(filteredSW) {
						m.renderCuratedSoftwareCard(p, filteredSW[i+1])
					} else {
						ui.Box().Style(s.Grow(1))
					}
				})
			}
			})
		})
	})
}

func (m *Module) renderAppXCard(p uikit.Palette, app wintweak.AppXApp) {
	checked := !app.Protected && m.wtWS.SelectedAppX.Has(app.ID)
	card := ui.Column().Key("wt-appx-"+app.ID).Style(s.Grow(1), s.MinWidth(0), s.Padding(10, 12), s.Gap(5))
	uikit.StyleCard(card, p, checked, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			uikit.RenderCheckbox(p, "wt-appx-chk-"+app.ID, checked, app.Protected, app.Name, func() {
				m.wtWS.SelectedAppX.Toggle(app.ID)
				m.bumpBody()
			})

			ui.Text(app.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			if app.Protected {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_wintweak_ui_appx_protected"))
			} else if app.SafeToRemove {
				uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_appx_safe_tag"))
			}
			if app.Installed {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_appx_installed"))
			} else {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_wintweak_ui_appx_not_installed"))
			}
		})

		ui.Text(app.Description).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1))
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

			ui.Text(app.PackagePattern).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
			if app.Installed && !app.Protected {
				uikit.RenderDangerAction(p, "wt-appx-rm-"+app.ID, uikit.IconTrash, i18n.T("t_wintweak_ui_appx_uninstall"), func() {
					m.RunAppXActionInTerminal(app, false)
				})

			} else if !app.Installed && app.WingetID != "" {
				uikit.RenderPillButton(p, "wt-appx-add-"+app.ID, uikit.IconDownload, i18n.T("t_wintweak_ui_appx_reinstall"), false, func() {
					m.RunAppXActionInTerminal(app, true)
				})

			}
		})
	})
}

func (m *Module) renderCuratedSoftwareCard(p uikit.Palette, sw wintweak.CuratedSoftware) {
	checked := m.wtWS.SelectedSoftware.Has(sw.ID)
	card := ui.Column().Key("wt-sw-"+sw.ID).Style(s.Grow(1), s.MinWidth(0), s.Padding(10, 12), s.Gap(5))
	uikit.StyleCard(card, p, sw.Installed || checked, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			uikit.RenderCheckbox(p, "wt-sw-chk-"+sw.ID, checked, false, sw.Name, func() {
				m.wtWS.SelectedSoftware.Toggle(sw.ID)
				m.bumpBody()
			})

			ui.Text(sw.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			if sw.Installed {
				lbl := i18n.T("t_wintweak_ui_appx_installed")
				if sw.Version != "" {
					lbl += " " + sw.Version
				}
				uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, lbl)
			}
		})

		ui.Text(sw.Description).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1))
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

			ui.Text(sw.WingetID).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
			uikit.RenderCopyIconButton(p, "wtsw-cp-"+sw.ID, sw.Name, wintweak.SoftwareInstallCommand(sw), m.copyText)
			if sw.Installed {
				uikit.RenderPillButton(p, "wtsw-un-"+sw.ID, uikit.IconTrash, i18n.T("t_wintweak_ui_sw_uninstall"), false, func() {
					m.RunSoftwareActionInTerminal(sw, false)
				})

			} else {
				uikit.RenderPrimaryAction(p, "wtsw-in-"+sw.ID, uikit.IconDownload, i18n.T("t_wintweak_ui_sw_install"), func() {
					m.RunSoftwareActionInTerminal(sw, true)
				})

			}
		})
	})
}

func (m *Module) renderWinTweakToolsAndSnapshotsTab(p uikit.Palette) {
	st := m.ensureSysOpsUI()
	if !st.IMELoaded && !st.IMELoading {
		ui.Current().After(0, m.ensureIMECleanupLoaded)
	}
	ui.ScrollView().Key("wt-scroll-tools").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(12), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() wtBodyKey {
				return m.wtBodyStateKey(true)
			}, func(k wtBodyKey) {
				lq := strings.ToLower(k.query)
				cleanups := wintweak.CleanupActions()
				tools := wintweak.QuickTools()

			// 零、当前用户多余繁体输入语言专项清理（独立于双向开关列表，增量快照无损回退）
			m.renderIMECleanupMaintenanceCard(p, lq)

			// 一、Dism++ 风格安全空间回收与组件瘦身
			ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {

				ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Cyan), s.NoShrink(true))

				ui.Text(i18n.T("t_wintweak_ui_cleanup_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			})
			for _, act := range cleanups {
				if lq != "" && !strings.Contains(strings.ToLower(act.Name+" "+act.Subtitle+" "+act.Description+" "+act.Command), lq) {
					continue
				}
				m.renderCleanupActionCard(p, act)
			}

			// 二、经典系统面板与常用维护入口
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true), s.Padding(6, 0, 0, 0)).Children(func() {

				ui.Icon(uikit.IconSettings).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))

				ui.Text(i18n.T("t_wintweak_ui_quicktools_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				ui.Spacer()
				dnsLbl := i18n.T("t_wintweak_ui_btn_flush_dns")
				if m.wtWS.Busy && m.wtWS.BusyToolID == "flush_dns" {
					dnsLbl = i18n.T("t_wintweak_ui_btn_running")
				}
				uikit.RenderPillButton(p, "wt-m-dns", uikit.IconNetwork, dnsLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "flush_dns", func() {
					m.RunFlushDNSAsync()
				})

				icoLbl := i18n.T("t_wintweak_ui_btn_refresh_icon")
				if m.wtWS.Busy && m.wtWS.BusyToolID == "refresh_icon" {
					icoLbl = i18n.T("t_wintweak_ui_btn_running")
				}
				uikit.RenderPillButton(p, "wt-m-icon", uikit.IconRefresh, icoLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "refresh_icon", func() {
					m.RunRefreshIconCacheAsync()
				})

				uikit.RenderPillButton(p, "wt-m-hosts", uikit.IconEdit, i18n.T("t_wintweak_ui_btn_edit_hosts"), false, func() {
					m.OpenWinHostsFile()
				})

				rpLbl := i18n.T("t_wintweak_ui_btn_restore_point")
				if m.wtWS.Busy && m.wtWS.BusyToolID == "restore_point" {
					rpLbl = i18n.T("t_wintweak_ui_btn_running")
				}
				uikit.RenderPillButton(p, "wt-m-rp", uikit.IconShield, rpLbl, m.wtWS.Busy && m.wtWS.BusyToolID == "restore_point", func() {
					m.RequestCreateRestorePoint()
				})

				uikit.RenderPillButton(p, "wt-m-exp-prof", uikit.IconDownload, i18n.T("t_wintweak_ui_btn_export_profile"), false, func() {
					m.ExportTweakProfileAsync()
				})

				uikit.RenderPillButton(p, "wt-m-imp-prof", uikit.IconUpload, i18n.T("t_wintweak_ui_btn_import_profile"), false, func() {
					m.ImportTweakProfileAsync()
				})

			})

			var filteredTools []wintweak.QuickTool
			for _, t := range tools {
				if lq != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Description+" "+t.Command), lq) {
					continue
				}
				filteredTools = append(filteredTools, t)
			}
			for i := 0; i < len(filteredTools); i += 3 {
				ui.Row().Style(s.Gap(8), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
					for j := 0; j < 3; j++ {
						if i+j < len(filteredTools) {
							m.renderQuickToolCard(p, filteredTools[i+j])
						} else {
							ui.Box().Style(s.Grow(1))
						}
					}
				})
			}

			// 三、本机调优快照与一键回退
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {

				ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))

				ui.Text(i18n.T("t_wintweak_ui_snapshots_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
				uikit.RenderPillButton(p, "wt-go-history", uikit.IconHistory, i18n.T("t_wintweak_ui_snapshots_open_history"), false, func() {
					if m.host != nil {
						m.host.Navigate(host.ModuleHistory, "wintweak")
					}
				})

			})

			if len(m.wtWS.Snapshots) == 0 {

				ui.Row().Style(s.Width(s.Fill), s.Padding(14), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Gap(8)).Children(func() {

					ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(16, 16), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Text(i18n.T("t_wintweak_ui_snapshots_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
			} else {
				for _, sn := range m.wtWS.Snapshots {
					m.renderWinTweakSnapshotRow(p, sn)
				}
			}
			})
		})
	})
}

func (m *Module) renderIMECleanupMaintenanceCard(p uikit.Palette, lq string) {
	st := m.ensureSysOpsUI()
	secTitle := i18n.T("t_sysops_ime_section_title")
	cardTitle := i18n.T("t_sysops_ime_card_title")
	detected := formatIMEDetectedSummary(st.IMEState)
	kept := strings.Join(st.IMEState.KeptLangTags, ", ")
	if kept == "" {
		kept = "zh-Hans-CN"
	}
	if lq != "" {
		hay := strings.ToLower(secTitle + " " + cardTitle + " " + detected + " " + kept + " ime cht zh-hant bopomofo")
		if !strings.Contains(hay, lq) {
			return
		}
	}

	ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
		ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(secTitle).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
	})

	active := st.IMELoaded && st.IMEState.Supported && st.IMEState.HasExtraTraditional
	card := ui.Column().Key("wt-ime-cleanup-card").Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(6))
	uikit.StyleCard(card, p, active, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(cardTitle).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, wintweak.ScopeLabel(wintweak.ScopeUser))
					switch {
					case !st.IMELoaded || st.IMELoading || st.IMEBusy:
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_busy"))
					case !st.IMEState.Supported && st.IMEState.UnsupportedReason == "traditional_ui":
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_sysops_ime_badge_protected"))
					case !st.IMEState.Supported:
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_sysops_ime_badge_no_simp"))
					case st.IMEState.HasExtraTraditional:
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sysops_ime_badge_detected"))
					default:
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_sysops_ime_badge_clean"))
					}
				})

				var summaryTxt string
				switch {
				case !st.IMELoaded && st.IMELoading:
					summaryTxt = i18n.T("t_wintweak_ui_busy")
				case !st.IMEState.Supported && st.IMEState.UnsupportedReason == "traditional_ui":
					summaryTxt = i18n.T("t_sysops_ime_summary_protected")
				case !st.IMEState.Supported:
					summaryTxt = i18n.T("t_sysops_ime_summary_no_simp")
				case st.IMEState.HasExtraTraditional:
					summaryTxt = i18n.Tf("t_sysops_ime_summary_detected", i18n.Args{"detected": detected, "kept": kept})
				default:
					summaryTxt = i18n.Tf("t_sysops_ime_summary_clean", i18n.Args{"kept": kept})
				}
				ui.Text(summaryTxt).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			})

			ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if st.IMELastSnapPath != "" {
					uikit.RenderPillButton(p, "wt-ime-rollback", uikit.IconHistory, i18n.T("t_sysops_ime_btn_rollback"), st.IMEBusy || st.IMELoading, func() {
						m.RequestRollbackExtraTraditionalIME()
					})
				}
				uikit.RenderPillButton(p, "wt-ime-refresh", uikit.IconRefresh, i18n.T("t_sysops_ime_btn_refresh"), st.IMELoading || st.IMEBusy, func() {
					m.RefreshIMECleanupAsync(true)
				})
				if st.IMELoaded && st.IMEState.Supported && st.IMEState.HasExtraTraditional && !st.IMEBusy && !st.IMELoading {
					uikit.RenderPrimaryAction(p, "wt-ime-clean", uikit.IconSparkle, i18n.T("t_sysops_ime_btn_clean"), func() {
						m.RequestCleanExtraTraditionalIME()
					})
				}
			})
		})

		if st.IMELoaded && st.IMEState.Supported && st.IMEState.HasWinUIOverrideLock {
			ui.Text(i18n.T("t_sysops_ime_win_override_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning))
		}
		if strings.TrimSpace(st.IMEState.Error) != "" {
			ui.Text(st.IMEState.Error).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
		}
		if st.IMENotice != "" {
			ui.Text(st.IMENotice).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning))
		}
	})
}

func (m *Module) renderCleanupActionCard(p uikit.Palette, act wintweak.CleanupAction) {
	riskBg, riskFg := p.SuccessSoft, p.Success
	if act.Risk == wintweak.RiskMedium {
		riskBg, riskFg = p.WarningSoft, p.Warning
	}
	card := ui.Column().Key("wt-cln-"+act.ID).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(5))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(act.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					uikit.RenderTinyTag(p, riskBg, riskFg, wintweak.RiskLabel(act.Risk))
					if act.NeedsAdmin {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, wintweak.ScopeLabel(wintweak.ScopeMachine))
					}
				})

				ui.Text(act.Subtitle).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			})
			uikit.RenderCopyIconButton(p, "wtcln-cp-"+act.ID, act.Name, act.Command, m.copyText)
			uikit.RenderPillButton(p, "wtcln-run-"+act.ID, uikit.IconTerminal, i18n.T("t_wintweak_ui_cleanup_run"), true, func() {
				m.RunCleanupActionInTerminal(act)
			})

		})

		ui.Box().Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(6), s.Background(p.CodeBg)).Children(func() {

			ui.Text(act.Command).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
		if act.Warning != "" {

			ui.Text(act.Warning).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning))
		}
	})
}

func (m *Module) renderQuickToolCard(p uikit.Palette, tool wintweak.QuickTool) {
	btn := ui.ButtonBase().Key("wt-qt-"+tool.ID).Style(
		s.Grow(1), s.MinWidth(0), s.Padding(9, 11), s.Radius(9),
		s.Justify(s.Start), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	).Label(tool.Name)
	btn.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {

				ui.Text(tool.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
				if tool.NeedsAdmin {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, "UAC")
				}
			})

			ui.Text(tool.Description).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
		})

		ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	btn.OnClick(uikit.Action(func() {
		m.LaunchWinQuickTool(tool)
	}))
}

func (m *Module) renderWinTweakSnapshotRow(p uikit.Palette, sn wintweak.SnapshotEntry) {
	card := ui.Column().Key("wt-snap-"+sn.Meta.ID).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(6))
	uikit.StyleCard(card, p, sn.Meta.IsBaseline, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(sn.ActionTitle).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					if sn.Meta.IsBaseline {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_snapshots_baseline_badge"))
					}
					if sn.ChangeCount > 0 {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_wintweak_ui_count_items", i18n.Args{"count": sn.ChangeCount}))
					}
				})

				ui.Text(m.formatDateTimeWithTZ(sn.Meta.CreatedAt)).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
			if m.wtWS.Busy && m.wtWS.BusySnapID == sn.Meta.ID {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_rolling_back"))
			} else {
				uikit.RenderPrimaryAction(p, "wt-rb-"+sn.Meta.ID, uikit.IconHistory, i18n.T("t_wintweak_ui_snapshots_rollback"), func() {
					m.RequestRollbackWinTweakSnapshot(sn)
				})
			}

		})
		if strings.TrimSpace(sn.DiffPreview) != "" {

			ui.Column().Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(2), s.Radius(7), s.Background(p.CodeBg)).Children(func() {
				lines := strings.Split(strings.TrimSpace(sn.DiffPreview), "\n")
				maxShow := 4
				for idx, line := range lines {
					if idx >= maxShow {

						ui.Textf("... (+%d)", len(lines)-maxShow).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted))
						break
					}
					fg := p.TextSecondary
					if strings.HasPrefix(line, "+") {
						fg = p.Success
					} else if strings.HasPrefix(line, "-") {
						fg = p.Danger
					}

					ui.Text(line).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(fg), s.SingleLine(true))
				}
			})
		}
	})
}

func (m *Module) renderWinTweakLoadingBanner(p uikit.Palette) {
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

	bar := ui.Row().Key("wt-loading-banner").Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(0, 12), s.Gap(10), s.Radius(9), s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Align(s.Center))
	bar.Children(func() {

		ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(fg), s.NoShrink(true))

		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.Grow(1), s.SingleLine(true))

		const trackW = float32(124)
		const thumbW = float32(42)
		trackCol := p.Card
		trackBorder := border
		thumbCol := fg

		// 平滑循环进度指示条（60fps GPU 绘制，卸载即停止零唤醒）
		ui.Box().Style(s.Width(trackW), s.Height(6), s.Radius(99), s.Overflow(s.Clip), s.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
			phase := float32(pt.Now().UnixMilli()%1400) / 1400.0
			offset := phase * max(float32(0), r.W-thumbW)
			pt.Fill(r, trackCol, r.H*0.5)
			pt.Fill(ui.Rect{X: r.X + offset, Y: r.Y, W: min(thumbW, r.W), H: r.H}, thumbCol, r.H*0.5)
			pt.Border(r, trackBorder, 1, r.H*0.5)
			pt.RepaintAfter(16 * time.Millisecond)
		})
	})
}
