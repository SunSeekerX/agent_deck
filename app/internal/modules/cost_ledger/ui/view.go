package ui

import (
	"fmt"
	"math"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	costledger "agent_deck/internal/modules/cost_ledger"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type costLedgerMainKey struct {
	rev          uint64
	sourceTab    int
	breakdownTab int
	hasSummary   bool
	loading      bool
	computedAt   int64
	loadErr      string
	query        string
	dailyUSD     float64
	monthlyUSD   float64
	privacyMask  bool
	locale       string
}

type costBudgetOptsKey struct {
	rev        uint64
	dailyUSD   float64
	monthlyUSD float64
	budgetErr  string
	locale     string
}

type costPricingHeaderKey struct {
	rev       uint64
	expanded  bool
	customCnt int
	saving    bool
	locale    string
}

type costPricingRowsKey struct {
	rev          uint64
	q            string
	globalQ      string
	adding       bool
	editingModel string
	customCnt    int
	pricingVer   uint64
	errMsg       string
	locale       string
}

// renderCostLedgerTab 渲染完整 AI 效能账本卡片流：KPI 预算卡、5h/7d 配额雷达、365 天日历、三维排行与预算/单价配置。
func (m *Module) renderCostLedgerTab(p uikit.Palette, st *costLedgerUIState) {
	ui.DynamicOn(func() costLedgerMainKey {
		m.summaryRev.Track()
		uikit.TrackQuery()
		cfg := m.config()
		return costLedgerMainKey{
			rev:          m.summaryRev.Peek(),
			sourceTab:    st.SourceTab,
			breakdownTab: st.BreakdownTab,
			hasSummary:   st.HasSummary,
			loading:      st.Loading,
			computedAt:   st.LastComputedAt.UnixNano(),
			loadErr:      st.LoadError,
			query:        m.query(),
			dailyUSD:     cfg.BudgetDailyUSD,
			monthlyUSD:   cfg.BudgetMonthlyUSD,
			privacyMask:  m.privacyMask(),
			locale:       i18n.Active(),
		}
	}, func(_ costLedgerMainKey) {
		if !m.isCurrentInputFailed(st) {
			m.EnsureFresh(false)
		}
		sum := st.Summary
		ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
			for i, key := range []string{"t_cost_source_linked", "t_cost_source_sessions", "t_cost_source_gateway"} {
				idx := i
				uikit.RenderToggleChip(p, fmt.Sprintf("cost-source-%d", idx), i18n.T(key), st.SourceTab == idx, func() {
					if st.SourceTab == idx {
						return
					}
					st.SourceTab = idx
					if st.LoadError != "" {
						st.LastFailedFingerprint = ""
						st.hasFailedFastKey = false
						m.EnsureFresh(false)
					}
					m.summaryRev.Bump()
				})
			}
		})

		ui.Text(i18n.T("t_cost_sources_notice")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))

		if st.LoadError != "" {
			ui.Row().Key("cost-load-error-card").Style(
				style.Width(style.Fill), style.Padding(10, 14), style.Gap(10),
				style.Radius(9), style.Background(p.DangerSoft),
				style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)),
				style.Align(style.Center), style.Wrap(true),
			).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Danger), style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.MinWidth(200), style.Gap(2)).Children(func() {
					ui.Text(i18n.T("t_cost_load_failed_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Danger))
					ui.Text(st.LoadError).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
				})
				uikit.RenderPillButton(p, "cost-retry-load", uikit.IconRefresh, i18n.T("t_cost_btn_retry"), true, func() {
					if !st.Loading {
						m.RetryLoad()
					}
				})
			})
			if !st.HasSummary {
				return
			}
		}
		if st.SourceTab == 1 && sum.UnlinkedSessions != nil {
			sum = *sum.UnlinkedSessions
		}
		if st.SourceTab == 2 && sum.UnlinkedGateway != nil {
			sum = *sum.UnlinkedGateway
		}

		if sum.UnlocatedTokens > 0 {
			ui.Text(i18n.Tf("t_cost_time_unknown", i18n.Args{"tokens": uikit.FormatTokens(sum.UnlocatedTokens)})).Style(style.FontSize(p.FS(11)), style.TextColor(p.Warning))
		}

		// 1. 4 枚核心 KPI 卡片
		ui.Row().Style(style.Gap(10), style.Wrap(true), style.Align(style.Stretch)).Children(func() {
			m.renderCostKPICardWithBudget(
				p, "cost-kpi-today",
				i18n.T("t_cost_kpi_today"),
				formatUSD(sum.TodayUSD),
				i18n.Tf("t_cost_kpi_today_sub", i18n.Args{
					"week": formatUSD(sum.Last7DaysUSD),
					"all":  formatUSD(sum.AllTimeUSD),
				}),
				p.Accent,
				0, 0, false, false,
			)

			m.renderCostKPICardWithBudget(
				p, "cost-kpi-month",
				i18n.T("t_cost_kpi_month"),
				formatUSD(sum.Last30DaysUSD),
				i18n.Tf("t_cost_kpi_month_sub", i18n.Args{
					"sessions": sum.TotalSessions,
					"calls":    sum.TotalGatewayCalls,
				}),
				p.Cyan,
				0, 0, false, false,
			)

			cacheSub := i18n.T("t_cost_kpi_cache_none")
			if sum.TotalCacheReadTokens > 0 || sum.CacheSavedUSD > 0 {
				cacheSub = i18n.Tf("t_cost_kpi_cache_saved", i18n.Args{
					"saved": formatUSD(sum.CacheSavedUSD),
					"read":  uikit.FormatTokens(sum.TotalCacheReadTokens),
				})
			}
			m.renderCostKPICardWithBudget(
				p, "cost-kpi-cache",
				i18n.T("t_cost_kpi_cache"),
				fmt.Sprintf("%.1f%%", sum.CacheHitRate),
				cacheSub,
				p.Success,
				0, 0, false, false,
			)

			m.renderCostKPICardWithBudget(
				p, "cost-kpi-tokens",
				i18n.T("t_cost_kpi_tokens"),
				uikit.FormatTokens(sum.TotalTokens),
				i18n.Tf("t_cost_kpi_tokens_sub", i18n.Args{
					"in":     uikit.FormatTokens(sum.TotalInputTokens),
					"out":    uikit.FormatTokens(sum.TotalOutputTokens),
					"reason": uikit.FormatTokens(sum.TotalReasoningTokens),
				}),
				p.Purple,
				0, 0, false, false,
			)
		})

		// 2. 5 小时 / 7 天订阅配额滚动窗口雷达卡
		if st.Summary.GatewayTotals != nil {
			m.renderCostQuotaRadarCard(p, st.Summary.GatewayTotals.Quotas)
		}

		// 3. GitHub 风格 52 周 × 7 天原生 GPU 贡献热力日历
		m.renderCostContributionCalendarCard(p, st, sum)

		// 4. 按 Agent / 按模型 / 按项目 三维消耗横向占比排行
		m.renderCostBreakdownCard(p, st, sum)

		// 5. 日/月预算红线概览
		if budget := st.Summary.GatewayTotals; budget != nil {
			ui.Text(i18n.T("t_cost_budget_gateway")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			ui.Row().Style(style.Gap(10), style.Wrap(true)).Children(func() {
				m.renderCostKPICardWithBudget(p, "gateway-budget-day", i18n.T("t_cost_kpi_today"), formatUSD(budget.TodayUSD), "", p.Accent, budget.BudgetDailyUSD, budget.DailyBudgetPct, budget.DailyBudgetWarn, budget.DailyBudgetAlert)
				m.renderCostKPICardWithBudget(p, "gateway-budget-month", i18n.T("t_cost_kpi_month"), formatUSD(budget.Last30DaysUSD), "", p.Cyan, budget.BudgetMonthlyUSD, budget.MonthlyBudgetPct, budget.MonthlyBudgetWarn, budget.MonthlyBudgetAlert)
			})
		}
	})

	// 5.5 日/月预算红线设置条（输入框永久挂载在账本 DynamicOn 外部）
	m.renderCostBudgetSettingsCard(p, st)

	// 6. 可编辑离线模型单价表折叠面板（搜索框独立保活，不因输入丢失焦点）
	m.renderCostPricingTableCard(p, st)
}

func (m *Module) renderCostKPICardWithBudget(
	p uikit.Palette,
	key, title, val, sub string,
	accent style.Color,
	budgetLimit, budgetPct float64,
	warn, alert bool,
) {
	card := ui.Column().Key(key).Style(style.Grow(1), style.MinWidth(210), style.Padding(11, 13), style.Gap(5))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

			ui.Text(title).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
			if alert {
				uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_cost_budget_badge_alert"))
			} else if warn {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_cost_budget_badge_warn"))
			}
		})

		valCol := accent
		if alert {
			valCol = p.Danger
		} else if warn {
			valCol = p.Warning
		}

		ui.Text(val).Style(style.FontSize(p.FS(19)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(valCol), style.SingleLine(true)).Direction(ui.LeftToRight)

		ui.Text(sub).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true))

		if budgetLimit > 0 {
			barCol := p.Success
			if alert {
				barCol = p.Danger
			} else if warn {
				barCol = p.Warning
			}
			pctClamped := uikit.Clamp01Float32(float32(budgetPct / 100.0))
			ui.Column().Style(style.Width(style.Fill), style.Gap(3), style.Padding(2, 0, 0, 0)).Children(func() {

				ui.Box().Style(style.Width(style.Fill), style.Height(5), style.Radius(99), style.Background(p.SurfaceSub), style.Overflow(style.Clip)).Children(func() {
					if pctClamped > 0 {

						ui.Box().Style(style.Width(style.Percent(max(float32(4), pctClamped*100))), style.Height(style.Fill), style.Radius(99), style.Background(barCol))
					}
				})

				ui.Text(i18n.Tf("t_cost_budget_bar_label", i18n.Args{
					"pct":   fmt.Sprintf("%.0f", budgetPct),
					"limit": formatUSD(budgetLimit),
				})).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(barCol), style.SingleLine(true))
			})
		}
	})
}

func (m *Module) renderCostQuotaRadarCard(p uikit.Palette, quotas []costledger.QuotaWindowStatus) {
	card := ui.Column().Key("cost-quota-card").Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(10))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Cyan), style.NoShrink(true))

			ui.Text(i18n.T("t_cost_quota_gateway")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			ui.Spacer()

			ui.Text(i18n.T("t_cost_quota_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
		})

		ui.Row().Style(style.Gap(8), style.Wrap(true), style.Align(style.Stretch)).Children(func() {
			for _, q := range quotas {
				qCopy := q
				barCol := p.TextMuted
				statusBg, statusFg := p.SurfaceSub, p.TextMuted
				statusLbl := i18n.T("t_cost_quota_status_idle")
				switch qCopy.Status {
				case "critical":
					barCol = p.Danger
					statusBg, statusFg = p.DangerSoft, p.Danger
					statusLbl = i18n.T("t_cost_quota_status_critical")
				case "warn":
					barCol = p.Warning
					statusBg, statusFg = p.WarningSoft, p.Warning
					statusLbl = i18n.T("t_cost_quota_status_warn")
				case "ok":
					barCol = p.Success
					statusBg, statusFg = p.SuccessSoft, p.Success
					statusLbl = i18n.T("t_cost_quota_status_ok")
				}

				winBadge := i18n.T("t_cost_quota_win_7d")
				if qCopy.WindowKind == "5h" {
					winBadge = i18n.T("t_cost_quota_win_5h")
				}

				tileBg := p.Canvas
				tileBorder := p.Border
				if qCopy.Status == "critical" {
					tileBorder = p.Danger.Alpha(0.45)
				} else if qCopy.Status == "warn" {
					tileBorder = p.Warning.Alpha(0.45)
				}

				ui.Column().Key("cost-q-"+qCopy.ID).Style(style.Grow(1), style.MinWidth(270), style.Padding(9, 11), style.Gap(6), style.Radius(8), style.Background(tileBg), style.BorderWidth(1), style.BorderColor(tileBorder)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						uikit.RenderAgentIcon(p, qCopy.Provider, 18)

						ui.Text(qCopy.PlanLabel).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, winBadge)
						uikit.RenderTinyTag(p, statusBg, statusFg, statusLbl)
					})
					if qCopy.UncertainTokens > 0 {

						ui.Text(i18n.Tf("t_cost_quota_unknown", i18n.Args{"tokens": uikit.FormatTokens(qCopy.UncertainTokens)})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning))
					}

					pctClamped := uikit.Clamp01Float32(float32(qCopy.ProgressPct / 100.0))
					ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {

						ui.Box().Style(style.Grow(1), style.Height(6), style.Radius(99), style.Background(p.SurfaceSub), style.Overflow(style.Clip)).Children(func() {
							if pctClamped > 0 {

								ui.Box().Style(style.Width(style.Percent(max(float32(3), pctClamped*100))), style.Height(style.Fill), style.Radius(99), style.Background(barCol))
							}
						})

						ui.Textf("%.0f%%", math.Min(999, qCopy.ProgressPct)).Style(style.Width(38), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(
							p.FW(700))), style.FontFeatures("tnum"), style.TextColor(statusFg), style.SingleLine(true)).Direction(ui.LeftToRight)
					})

					usageTxt := ""
					switch qCopy.UnitName {
					case "credits":
						usageTxt = i18n.Tf("t_cost_quota_usage_credits", i18n.Args{
							"used":   fmt.Sprintf("%.1f", qCopy.UsedUnits),
							"limit":  fmt.Sprintf("%.0f", qCopy.UnitLimit),
							"tokens": uikit.FormatTokens(qCopy.UsedTokens),
						})
					case "requests":
						usageTxt = i18n.Tf("t_cost_quota_usage_requests", i18n.Args{
							"used":   fmt.Sprintf("%.0f", qCopy.UsedUnits),
							"limit":  fmt.Sprintf("%.0f", qCopy.UnitLimit),
							"tokens": uikit.FormatTokens(qCopy.UsedTokens),
						})
					default:
						usageTxt = i18n.Tf("t_cost_quota_usage_tokens", i18n.Args{
							"used":  uikit.FormatTokens(qCopy.UsedTokens),
							"limit": uikit.FormatTokens(qCopy.EstimatedLimit),
							"cost":  formatUSD(qCopy.UsedCostUSD),
						})
					}

					resetTxt := i18n.T("t_cost_quota_no_reset")
					if qCopy.ResetIn > 0 {
						resetTxt = i18n.Tf("t_cost_quota_reset_in", i18n.Args{"left": formatQuotaResetDuration(qCopy.ResetIn)})
					}
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

						ui.Text(usageTxt).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))

						ui.Text(resetTxt).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
					})
				})
			}
		})
	})
}

func contributionLevelColors(p uikit.Palette) [5]style.Color {
	if p.Dark {
		return [5]style.Color{
			p.SurfaceSub,
			style.Hex("#0E4429"),
			style.Hex("#006D32"),
			style.Hex("#26A641"),
			style.Hex("#39D353"),
		}
	}
	return [5]style.Color{
		p.SurfaceSub,
		style.Hex("#BBE7CB"),
		style.Hex("#6FD195"),
		style.Hex("#2DA463"),
		style.Hex("#16794B"),
	}
}

func calendarGridGeometry(boundsW, boundsH float32, numWeeks int) (cellSize, gap, originX, originY float32) {
	if numWeeks <= 0 {
		numWeeks = 53
	}
	const rows = 7
	padX := float32(4)
	padY := float32(4)
	availW := boundsW - padX*2
	availH := boundsH - padY*2
	if availW < 40 {
		availW = 40
	}
	if availH < 40 {
		availH = 40
	}
	gap = 3
	cellByW := (availW - float32(numWeeks-1)*gap) / float32(numWeeks)
	cellByH := (availH - float32(rows-1)*gap) / float32(rows)
	cellSize = cellByW
	if cellByH < cellSize {
		cellSize = cellByH
	}
	if cellSize < 5 {
		gap = 1.5
		cellSize = max(float32(3.5), (availW-float32(numWeeks-1)*gap)/float32(numWeeks))
	}
	if cellSize > 13 {
		cellSize = 13
	}
	totalW := float32(numWeeks)*cellSize + float32(numWeeks-1)*gap
	totalH := float32(rows)*cellSize + float32(rows-1)*gap
	originX = padX + max(float32(0), (availW-totalW)*0.5)
	originY = padY + max(float32(0), (availH-totalH)*0.5)
	return cellSize, gap, originX, originY
}

func (m *Module) renderCostContributionCalendarCard(p uikit.Palette, st *costLedgerUIState, sum costledger.LedgerSummary) {
	cal := sum.Calendar
	numWeeks := 53
	if len(cal) > 0 {
		numWeeks = cal[len(cal)-1].WeekIndex + 1
	}
	levelCols := contributionLevelColors(p)

	card := ui.Column().Key("cost-cal-card").Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(8))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Success), style.NoShrink(true))

			ui.Text(i18n.T("t_cost_cal_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_cost_cal_stats", i18n.Args{
				"active":  sum.ActiveDays,
				"streak":  sum.CurrentStreakDays,
				"longest": sum.LongestStreakDays,
			}))
			ui.Spacer()
			ui.Row().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {

				ui.Text(i18n.T("t_cost_cal_legend_less")).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
				for lv := 0; lv < 5; lv++ {

					ui.Box().Style(uikit.SizeAttr(10, 10), style.Radius(2.5), style.Background(levelCols[lv]), style.BorderWidth(0.5), style.BorderColor(p.Border))
				}

				ui.Text(i18n.T("t_cost_cal_legend_more")).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
			})
		})

		hoverSig := ui.NewSignal(st.HoverDayIndex)

		ui.Row().Style(style.Width(style.Fill), style.Height(22), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.DynamicOn(hoverSig.Get, func(hoverIdx int) {
				if hoverIdx >= 0 && hoverIdx < len(cal) {
					d := cal[hoverIdx]
					if d.Sessions > 0 || d.GatewayCalls > 0 || d.TotalTokens > 0 {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_cost_cal_hover_detail", i18n.Args{
							"date":     d.Date,
							"sessions": d.Sessions,
							"calls":    d.GatewayCalls,
							"tokens":   uikit.FormatTokens(d.TotalTokens),
							"cost":     formatUSD(d.CostUSD),
						}))
					} else {
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_cost_cal_hover_empty", i18n.Args{"date": d.Date}))
					}
				} else {
					ui.Text(i18n.T("t_cost_cal_hover_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
				}
			})
		})

		calBox := ui.Box().Key("cost-cal-canvas").Style(style.Width(style.Fill), style.Height(112)).Direction(ui.LeftToRight)
		calBox.OnPointerMove(func(px, py float32) {
			if len(cal) == 0 {
				return
			}
			b := calBox.Bounds()
			cellSize, gap, ox, oy := calendarGridGeometry(b.W, b.H, numWeeks)
			step := cellSize + gap
			col := int((px - ox) / step)
			row := int((py - oy) / step)
			found := -1
			if col >= 0 && col < numWeeks && row >= 0 && row < 7 {
				inX := px >= ox && px <= ox+float32(numWeeks)*step
				inY := py >= oy && py <= oy+7*step
				if inX && inY {
					idx := col*7 + row - cal[0].Weekday
					if idx >= 0 && idx < len(cal) && cal[idx].WeekIndex == col && cal[idx].Weekday == row {
						found = idx
					}
				}
			}
			if found != st.HoverDayIndex {
				st.HoverDayIndex = found
				hoverSig.Set(found)
				calBox.Repaint()
			}
		})
		calBox.OnHover(func(in bool) {
			if !in && st.HoverDayIndex != -1 {
				st.HoverDayIndex = -1
				hoverSig.Set(-1)
				calBox.Repaint()
			}
		})

		hoverStroke := p.Text
		emptyBorder := p.Border.Alpha(0.55)

		calBox.Draw(func(pt *ui.Painter, r ui.Rect) {
			if len(cal) == 0 || r.W < 40 || r.H < 40 {
				return
			}
			hoverIdx := hoverSig.Peek()
			cellSize, gap, ox, oy := calendarGridGeometry(r.W, r.H, numWeeks)
			step := cellSize + gap
			rad := float32(2.5)
			if cellSize < 7 {
				rad = 1.5
			}
			for i, day := range cal {
				x := r.X + ox + float32(day.WeekIndex)*step
				y := r.Y + oy + float32(day.Weekday)*step
				lv := day.Level
				if lv < 0 {
					lv = 0
				}
				if lv > 4 {
					lv = 4
				}
				if i == hoverIdx {
					pt.Fill(ui.Rect{X: x - 1.5, Y: y - 1.5, W: cellSize + 3, H: cellSize + 3}, hoverStroke, rad+1)
				} else if lv == 0 {
					pt.Fill(ui.Rect{X: x - 0.5, Y: y - 0.5, W: cellSize + 1, H: cellSize + 1}, emptyBorder, rad)
				}
				pt.Fill(ui.Rect{X: x, Y: y, W: cellSize, H: cellSize}, levelCols[lv], rad)
			}
		})

		if len(cal) >= 6 {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Padding(0, 6)).Direction(ui.LeftToRight).Children(func() {
				indices := []int{0, 73, 146, 219, 292, len(cal) - 1}
				for ti, idx := range indices {
					if ti > 0 {
						ui.Spacer()
					}
					lbl := cal[idx].Date
					if len(lbl) >= 7 {
						lbl = lbl[:7]
					}

					ui.Text(lbl).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
				}
			})
		}
	})
}

func (m *Module) renderCostBreakdownCard(p uikit.Palette, st *costLedgerUIState, sum costledger.LedgerSummary) {
	q := strings.ToLower(strings.TrimSpace(m.query()))

	card := ui.Column().Key("cost-breakdown-card").Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(9))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Text(i18n.T("t_cost_rank_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			ui.Spacer()
			uikit.RenderToggleChip(p, "cost-dim-agent", i18n.Tf("t_cost_rank_tab_agent", i18n.Args{"count": len(sum.ByAgent)}), st.BreakdownTab == 0, func() {
				st.BreakdownTab = 0
				m.summaryRev.Bump()
			})

			uikit.RenderToggleChip(p, "cost-dim-model", i18n.Tf("t_cost_rank_tab_model", i18n.Args{"count": len(sum.ByModel)}), st.BreakdownTab == 1, func() {
				st.BreakdownTab = 1
				m.summaryRev.Bump()
			})

			uikit.RenderToggleChip(p, "cost-dim-project", i18n.Tf("t_cost_rank_tab_project", i18n.Args{"count": len(sum.ByProject)}), st.BreakdownTab == 2, func() {
				st.BreakdownTab = 2
				m.summaryRev.Bump()
			})

		})

		var source []costledger.CostBreakdown
		switch st.BreakdownTab {
		case 1:
			source = sum.ByModel
		case 2:
			source = sum.ByProject
		default:
			source = sum.ByAgent
		}

		filtered := make([]costledger.CostBreakdown, 0, len(source))
		var maxCost float64
		var maxTok int64
		for _, item := range source {
			if q != "" {
				hay := strings.ToLower(item.Key + " " + item.Label)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			if item.CostUSD > maxCost {
				maxCost = item.CostUSD
			}
			if item.TotalTokens > maxTok {
				maxTok = item.TotalTokens
			}
			filtered = append(filtered, item)
		}

		if len(filtered) == 0 {

			ui.Text(i18n.T("t_cost_rank_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted), style.Padding(10, 4))
			return
		}

		limit := len(filtered)
		if limit > 15 {
			limit = 15
		}
		ui.Column().Style(style.Gap(6)).Children(func() {

			for i := 0; i < limit; i++ {
				item := filtered[i]
				ratio := float32(0)
				if maxCost > 0 {
					ratio = float32(item.CostUSD / maxCost)
				} else if maxTok > 0 {
					ratio = float32(item.TotalTokens) / float32(maxTok)
				}
				barCol := p.Accent
				if st.BreakdownTab == 1 {
					barCol = p.Cyan
				} else if st.BreakdownTab == 2 {
					barCol = p.Purple
				}

				ui.Row().Key(fmt.Sprintf("cost-rk-%d-%s", st.BreakdownTab, item.Key)).Style(style.Width(style.Fill), style.Padding(7, 10), style.Radius(8), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(10)).Children(func() {

					ui.Textf("#%d", i+1).Style(style.Width(26), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))

					if st.BreakdownTab == 0 {
						uikit.RenderAgentIcon(p, item.Key, 20)
					}

					ui.Column().Style(style.Width(216), style.NoShrink(true), style.Gap(1)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
							lbl := firstNonEmpty(item.Label, item.Key)
							if st.BreakdownTab == 0 {
								lbl = firstNonEmpty(item.Label, shortAgentName(item.Key))
							}

							lblAttrs := []style.Attr{
								style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true),
							}
							if st.BreakdownTab == 1 {
								lblAttrs = append(lblAttrs, style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))))
							}
							lblEl := ui.Text(lbl).Style(lblAttrs...)
							if st.BreakdownTab == 1 {
								lblEl.Direction(ui.LeftToRight)
							}
							if st.BreakdownTab == 1 && item.Estimated {
								uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_cost_rank_badge_est"))
							}
						})
						if st.BreakdownTab == 2 && item.Key != "" {

							ui.Text(m.maskPath(item.Key)).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						} else {

							ui.Text(i18n.Tf("t_cost_rank_row_meta", i18n.Args{
								"sessions": item.Sessions,
								"calls":    item.GatewayCalls,
								"tokens":   uikit.FormatTokens(item.TotalTokens),
							})).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
						}
					})

					ui.Box().Style(style.Grow(1), style.MinWidth(80), style.Height(7), style.Radius(99), style.Background(p.SurfaceSub), style.Overflow(style.Clip)).Children(func() {
						fillPct := max(float32(4), uikit.Clamp01Float32(ratio)*100)

						ui.Box().Style(style.Width(style.Percent(fillPct)), style.Height(style.Fill), style.Radius(99), style.Background(barCol))
					})

					if item.CacheSavedUSD > 0 {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.Tf("t_cost_rank_cache_saved", i18n.Args{
							"saved": formatUSD(item.CacheSavedUSD),
						}))
					}

					ui.Textf("%.1f%%", item.SharePct).Style(style.Width(46), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)

					ui.Text(formatUSD(item.CostUSD)).Style(style.Width(74), style.NoShrink(true), style.FontSize(p.FS(12)), style.FontWeight(style.Weight(
						p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
				})
			}
		})
	})
}

func (m *Module) renderCostBudgetSettingsCard(p uikit.Palette, st *costLedgerUIState) {
	card := ui.Column().Key("cost-budget-card").Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(9))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
			ui.Text(func() string {
				m.summaryRev.Track()
				return i18n.T("t_cost_budget_title")
			}).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			ui.Spacer()
			ui.Text(func() string {
				m.summaryRev.Track()
				return i18n.T("t_cost_budget_hint")
			}).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
		})

		ui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
			// 日/月预算输入框仅在外部同步或预设点选更新草稿时重置，后台账本刷新绝不失焦
			ui.DynamicOn(func() struct {
				seq    uint64
				locale string
			} {
				m.summaryRev.Track()
				return struct {
					seq    uint64
					locale string
				}{seq: st.BudgetSyncSeq, locale: i18n.Active()}
			}, func(_ struct {
				seq    uint64
				locale string
			}) {
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
					ui.Text(i18n.T("t_cost_budget_daily_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
					ui.Row().Style(style.Width(96), style.Height(28), style.Padding(0, 8), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {
						ui.TextInputBase(uikit.BindString(&st.DailyBudgetDraft)).
							Placeholder(i18n.T("t_cost_budget_placeholder")).
							OnSubmit(m.summaryRev.Action(func() {
								m.applyCostBudgetDrafts()
							})).
							Key("cost-budget-daily").
							Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
							Label(i18n.T("t_cost_budget_daily_label"))
					})
				})

				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
					ui.Text(i18n.T("t_cost_budget_monthly_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
					ui.Row().Style(style.Width(104), style.Height(28), style.Padding(0, 8), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {
						ui.TextInputBase(uikit.BindString(&st.MonthlyBudgetDraft)).
							Placeholder(i18n.T("t_cost_budget_placeholder")).
							OnSubmit(m.summaryRev.Action(func() {
								m.applyCostBudgetDrafts()
							})).
							Key("cost-budget-monthly").
							Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
							Label(i18n.T("t_cost_budget_monthly_label"))
					})
				})
			})

			ui.DynamicOn(func() costBudgetOptsKey {
				m.summaryRev.Track()
				cfg := m.config()
				return costBudgetOptsKey{
					rev:        m.summaryRev.Peek(),
					dailyUSD:   cfg.BudgetDailyUSD,
					monthlyUSD: cfg.BudgetMonthlyUSD,
					budgetErr:  st.BudgetErr,
					locale:     i18n.Active(),
				}
			}, func(bk costBudgetOptsKey) {
				uikit.RenderPrimaryAction(p, "cost-budget-save", uikit.IconCheck, i18n.T("t_cost_budget_btn_save"), func() {
					m.applyCostBudgetDrafts()
				})

				if bk.dailyUSD > 0 || bk.monthlyUSD > 0 {
					uikit.RenderPillButton(p, "cost-budget-clear", uikit.IconClose, i18n.T("t_cost_budget_btn_clear"), false, func() {
						m.setQuickBudgetPreset(0, 0)
					})
				}

				ui.Spacer()

				uikit.RenderToggleChip(p, "cost-bp-5", "$5 / $100", bk.dailyUSD == 5 && bk.monthlyUSD == 100, func() {
					m.setQuickBudgetPreset(5, 100)
				})
				uikit.RenderToggleChip(p, "cost-bp-15", "$15 / $300", bk.dailyUSD == 15 && bk.monthlyUSD == 300, func() {
					m.setQuickBudgetPreset(15, 300)
				})
				uikit.RenderToggleChip(p, "cost-bp-50", "$50 / $1000", bk.dailyUSD == 50 && bk.monthlyUSD == 1000, func() {
					m.setQuickBudgetPreset(50, 1000)
				})
			})
		})

		ui.Show(func() bool {
			m.summaryRev.Track()
			return st.BudgetErr != ""
		}, func() {
			ui.Text(func() string {
				m.summaryRev.Track()
				return st.BudgetErr
			}).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
		})
	})
}

func (m *Module) renderCostPricingTableCard(p uikit.Palette, st *costLedgerUIState) {
	card := ui.Column().Key("cost-pricing-card").Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(9))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.DynamicOn(func() costPricingHeaderKey {
			m.pricingRev.Track()
			return costPricingHeaderKey{
				rev:       m.pricingRev.Peek(),
				expanded:  st.PricingExpanded,
				customCnt: len(st.CustomPrices),
				saving:    st.PricingSaving,
				locale:    i18n.Active(),
			}
		}, func(hk costPricingHeaderKey) {
			ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				chev := uikit.IconChevronRight
				if hk.expanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(chev).Style(uikit.SizeAttr(13, 13), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Accent), style.NoShrink(true))
				ui.Text(i18n.T("t_cost_pricing_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
				if hk.customCnt > 0 {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_cost_pricing_custom_badge", i18n.Args{"count": hk.customCnt}))
				}
				ui.Spacer()
				if hk.customCnt > 0 {
					uikit.RenderPillButton(p, "cost-price-reset-all", uikit.IconRefresh, i18n.T("t_cost_pricing_btn_reset_all"), false, func() {
						if !st.PricingSaving {
							m.resetAllModelPrices()
						}
					})
				}
				toggleLbl := i18n.T("t_cost_btn_pricing_open")
				if hk.expanded {
					toggleLbl = i18n.T("t_cost_btn_pricing_close")
				}
				uikit.RenderPillButton(p, "cost-price-toggle", uikit.IconEdit, toggleLbl, hk.expanded, func() {
					st.PricingExpanded = !st.PricingExpanded
					m.pricingRev.Bump()
				})
			})
		})

		ui.Show(func() bool {
			m.pricingRev.Track()
			return st.PricingExpanded
		}, func() {
			searchSig := uikit.BindString(&st.PricingSearch)
			ui.Watch(func() string {
				m.pricingRev.Track()
				return st.PricingSearch
			}, func(v, _ string) {
				if searchSig.Peek() != v {
					searchSig.Set(v)
				}
			})

			ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				ui.Row().Style(style.Width(240), style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
					ui.TextInputBase(searchSig).
						Placeholder(i18n.T("t_cost_pricing_search_ph")).
						Key("cost-price-search").
						Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
						Label(i18n.T("t_cost_pricing_search_ph"))
				})
				ui.Spacer()
				ui.DynamicOn(func() struct {
					adding bool
					locale string
				} {
					m.pricingRev.Track()
					return struct {
						adding bool
						locale string
					}{adding: st.AddingCustomModel, locale: i18n.Active()}
				}, func(ak struct {
					adding bool
					locale string
				}) {
					uikit.RenderPillButton(p, "cost-price-add", uikit.IconPlus, i18n.T("t_cost_pricing_btn_add"), ak.adding, func() {
						if st.AddingCustomModel {
							m.cancelEditModelPrice()
						} else {
							m.startAddCustomModelPrice()
						}
					})
				})
			})

			ui.DynamicOn(func() costPricingRowsKey {
				m.pricingRev.Track()
				uikit.TrackQuery()
				return costPricingRowsKey{
					rev:          m.pricingRev.Peek(),
					q:            searchSig.Get(),
					globalQ:      m.query(),
					adding:       st.AddingCustomModel,
					editingModel: st.EditingModel,
					customCnt:    len(st.CustomPrices),
					pricingVer:   st.PricingVersion,
					errMsg:       st.PricingErr,
					locale:       i18n.Active(),
				}
			}, func(k costPricingRowsKey) {
				if k.errMsg != "" {
					ui.Text(k.errMsg).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
				}

				if k.adding {
					m.renderCostPricingEditorRow(p, st, "", true)
				}

				ui.Row().Style(style.Width(style.Fill), style.Padding(4, 10), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Text(i18n.T("t_cost_pricing_col_model")).Style(style.Grow(1), style.MinWidth(160), style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(i18n.T("t_cost_pricing_col_input")).Style(style.Width(68), style.NoShrink(true), style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(i18n.T("t_cost_pricing_col_output")).Style(style.Width(68), style.NoShrink(true), style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(i18n.T("t_cost_pricing_col_cache_read")).Style(style.Width(72), style.NoShrink(true), style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(i18n.T("t_cost_pricing_col_cache_write")).Style(style.Width(72), style.NoShrink(true), style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(i18n.T("t_cost_pricing_col_reasoning")).Style(style.Width(68), style.NoShrink(true), style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Box().Style(style.Width(134), style.NoShrink(true))
				})

				merged := costledger.MergedPricing(st.CustomPrices)
				filterQ := strings.ToLower(strings.TrimSpace(k.q))
				if filterQ == "" {
					filterQ = strings.ToLower(strings.TrimSpace(m.query()))
				}
				matched := 0
				ui.Column().Style(style.Gap(5)).Children(func() {
					for _, mp := range merged {
						mpCopy := mp
						if filterQ != "" {
							hay := strings.ToLower(mpCopy.Model + " " + mpCopy.DisplayName + " " + mpCopy.Provider)
							if !strings.Contains(hay, filterQ) {
								continue
							}
						}
						matched++
						if st.EditingModel == mpCopy.Model {
							m.renderCostPricingEditorRow(p, st, mpCopy.Model, false)
							continue
						}

						ui.Row().Key("cost-pr-"+mpCopy.Model).Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(8), style.Radius(7), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
							ui.Row().Style(style.Grow(1), style.MinWidth(160), style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(mpCopy.Model).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
								if mpCopy.Provider != "" {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, mpCopy.Provider)
								}
								if mpCopy.Custom {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_cost_pricing_tag_custom"))
								}
							})

							ui.Textf("$%.3g", mpCopy.InputPerM).Style(style.Width(68), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Textf("$%.3g", mpCopy.OutputPerM).Style(style.Width(68), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Textf("$%.3g", mpCopy.CacheReadPerM).Style(style.Width(72), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Success), style.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Textf("$%.3g", mpCopy.CacheWritePerM).Style(style.Width(72), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Textf("$%.3g", mpCopy.ReasoningPerM).Style(style.Width(68), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Purple), style.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Row().Style(style.Width(134), style.NoShrink(true), style.Gap(5), style.Justify(style.End), style.Align(style.Center)).Children(func() {
								uikit.RenderPillButton(p, "cost-pe-"+mpCopy.Model, uikit.IconEdit, i18n.T("t_cost_pricing_btn_edit"), false, func() {
									m.startEditModelPrice(mpCopy)
								})

								if mpCopy.Custom {
									uikit.RenderPillButton(p, "cost-prst-"+mpCopy.Model, uikit.IconRefresh, i18n.T("t_cost_pricing_btn_reset"), false, func() {
										if !st.PricingSaving {
											m.resetSingleModelPrice(mpCopy.Model)
										}
									})
								}
							})
						})
					}
				})
				if matched == 0 {
					ui.Text(i18n.T("t_cost_pricing_empty")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted), style.Padding(6, 4))
				}
			})
		})
	})
}

func (m *Module) renderCostPricingEditorRow(p uikit.Palette, st *costLedgerUIState, modelID string, isNew bool) {
	rowKey := "cost-pedit-new"
	if !isNew {
		rowKey = "cost-pedit-" + modelID
	}
	commitEdit := func() {
		if st.PricingSaving {
			return
		}
		target := modelID
		if isNew {
			target = st.NewModelIDDraft
		}
		m.commitModelPriceEdit(target, isNew)
	}

	ui.Column().Key(rowKey).Style(style.Width(style.Fill), style.Padding(9, 11), style.Gap(8), style.Radius(8), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			if isNew {
				ui.Row().Style(style.Width(210), style.Height(28), style.Padding(0, 8), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.BorderAccent), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {
					ui.TextInputBase(uikit.BindString(&st.NewModelIDDraft)).
						Placeholder(i18n.T("t_cost_pricing_new_model_ph")).
						OnSubmit(uikit.Action(commitEdit)).
						Key("cost-pe-newid").
						Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
						Label(i18n.T("t_cost_pricing_col_model"))
				})
			} else {
				ui.Text(modelID).Style(style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.Accent), style.SingleLine(true)).Direction(ui.LeftToRight)
			}
			ui.Spacer()
			uikit.RenderPrimaryAction(p, rowKey+"-save", uikit.IconCheck, i18n.T("t_cost_pricing_btn_save"), commitEdit)

			uikit.RenderPillButton(p, rowKey+"-cancel", uikit.IconClose, i18n.T("t_cost_pricing_btn_cancel"), false, func() {
				m.cancelEditModelPrice()
			})
		})

		ui.Row().Style(style.Gap(8), style.Wrap(true), style.Align(style.Center)).Children(func() {
			renderCompactPriceField(p, rowKey+"-in", i18n.T("t_cost_pricing_col_input"), &st.EditInputStr, commitEdit)
			renderCompactPriceField(p, rowKey+"-out", i18n.T("t_cost_pricing_col_output"), &st.EditOutputStr, commitEdit)
			renderCompactPriceField(p, rowKey+"-cr", i18n.T("t_cost_pricing_col_cache_read"), &st.EditCacheReadStr, commitEdit)
			renderCompactPriceField(p, rowKey+"-cw", i18n.T("t_cost_pricing_col_cache_write"), &st.EditCacheWriteStr, commitEdit)
			renderCompactPriceField(p, rowKey+"-rs", i18n.T("t_cost_pricing_col_reasoning"), &st.EditReasonStr, commitEdit)
		})
	})
}

func renderCompactPriceField(p uikit.Palette, key, label string, val *string, onEnter func()) {
	ui.Column().Style(style.Width(104), style.NoShrink(true), style.Gap(2)).Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))

		ui.Row().Style(style.Width(style.Fill), style.Height(26), style.Padding(0, 7), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {
			inp := ui.TextInputBase(uikit.BindString(val))
			if onEnter != nil {
				inp.OnSubmit(uikit.Action(onEnter))
			}
			inp.Key(key).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(
				p.MonoWeight())), style.TextColor(p.Text)).Label(label)
		})
	})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func shortAgentName(id string) string {
	switch id {
	case "claude":
		return "Claude"
	case "claude_desktop":
		return "Claude Desk"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini"
	case "grokbuild":
		return "Grok"
	case "opencode":
		return "OpenCode"
	case "cursor":
		return "Cursor"
	case "kiro":
		return "Kiro"
	case "antigravity":
		return "Antigravity"
	case "copilot":
		return "Copilot"
	case "vscode_copilot":
		return "VS Code"
	case "cline":
		return "Cline"
	case "roo":
		return "Roo Code"
	case "kilocode":
		return "Kilo Code"
	case "windsurf":
		return "Windsurf"
	case "zed":
		return "Zed"
	case "hermes":
		return "Hermes"
	case "omp":
		return "OMP"
	case "kimi":
		return "Kimi"
	case "openclaw":
		return "OpenClaw"
	case "goose":
		return "Goose"
	case "continue":
		return "Continue"
	case "workbuddy":
		return "WorkBuddy"
	case "codebuddy":
		return "CodeBuddy"
	case "zcode":
		return "ZCode"
	case "agents", "shared":
		return "SSOT"
	default:
		return id
	}
}
