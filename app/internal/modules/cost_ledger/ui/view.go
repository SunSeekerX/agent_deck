package ui

import (
	"fmt"
	"math"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	costledger "agent_deck/internal/modules/cost_ledger"
	"github.com/egoist/mygo/ui"
)

// renderCostLedgerTab 渲染完整 AI 效能账本卡片流：KPI 预算卡、5h/7d 配额雷达、365 天日历、三维排行与预算/单价配置。
func (m *Module) renderCostLedgerTab(c *ui.Context, p uikit.Palette, st *costLedgerUIState) {
	sum := st.Summary
	ui.Row(c).Gap(6).Wrap().Children(func() {
		for i, key := range []string{"t_cost_source_linked", "t_cost_source_sessions", "t_cost_source_gateway"} {
			if uikit.RenderToggleChip(c, p, fmt.Sprintf("cost-source-%d", i), i18n.T(key), st.SourceTab == i) {
				st.SourceTab = i
			}
		}
	})
	ui.Text(c, i18n.T("t_cost_sources_notice")).FontSize(p.FS(11)).TextColor(p.TextMuted)
	if st.LoadError != "" {
		ui.Text(c, st.LoadError).FontSize(p.FS(11)).TextColor(p.Danger)
	}
	if st.SourceTab == 1 && sum.UnlinkedSessions != nil {
		sum = *sum.UnlinkedSessions
	}
	if st.SourceTab == 2 && sum.UnlinkedGateway != nil {
		sum = *sum.UnlinkedGateway
	}
	if sum.UnlocatedTokens > 0 {
		ui.Text(c, i18n.Tf("t_cost_time_unknown", i18n.Args{"tokens": uikit.FormatTokens(sum.UnlocatedTokens)})).FontSize(p.FS(11)).TextColor(p.Warning)
	}

	// 1. 4 枚核心 KPI 卡片
	ui.Row(c).Gap(10).Wrap().AlignItems(ui.Stretch).Children(func() {
		m.renderCostKPICardWithBudget(
			c, p, "cost-kpi-today",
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
			c, p, "cost-kpi-month",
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
			c, p, "cost-kpi-cache",
			i18n.T("t_cost_kpi_cache"),
			fmt.Sprintf("%.1f%%", sum.CacheHitRate),
			cacheSub,
			p.Success,
			0, 0, false, false,
		)

		m.renderCostKPICardWithBudget(
			c, p, "cost-kpi-tokens",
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
		m.renderCostQuotaRadarCard(c, p, st.Summary.GatewayTotals.Quotas)
	}

	// 3. GitHub 风格 52 周 × 7 天原生 GPU 贡献热力日历
	m.renderCostContributionCalendarCard(c, p, st, sum)

	// 4. 按 Agent / 按模型 / 按项目 三维消耗横向占比排行
	m.renderCostBreakdownCard(c, p, st, sum)

	// 5. 日/月预算红线设置条
	if budget := st.Summary.GatewayTotals; budget != nil {
		ui.Text(c, i18n.T("t_cost_budget_gateway")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
		ui.Row(c).Gap(10).Wrap().Children(func() {
			m.renderCostKPICardWithBudget(c, p, "gateway-budget-day", i18n.T("t_cost_kpi_today"), formatUSD(budget.TodayUSD), "", p.Accent, budget.BudgetDailyUSD, budget.DailyBudgetPct, budget.DailyBudgetWarn, budget.DailyBudgetAlert)
			m.renderCostKPICardWithBudget(c, p, "gateway-budget-month", i18n.T("t_cost_kpi_month"), formatUSD(budget.Last30DaysUSD), "", p.Cyan, budget.BudgetMonthlyUSD, budget.MonthlyBudgetPct, budget.MonthlyBudgetWarn, budget.MonthlyBudgetAlert)
		})
	}
	m.renderCostBudgetSettingsCard(c, p, st)

	// 6. 可编辑离线模型单价表折叠面板
	m.renderCostPricingTableCard(c, p, st)
}

func (m *Module) renderCostKPICardWithBudget(
	c *ui.Context, p uikit.Palette,
	key, title, val, sub string,
	accent ui.Color,
	budgetLimit, budgetPct float64,
	warn, alert bool,
) {
	card := ui.Column(c.Key(key)).Grow(1).MinWidth(210).Padding(11, 13).Gap(5)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, title).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Grow(1).SingleLine()
			if alert {
				uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_cost_budget_badge_alert"))
			} else if warn {
				uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_cost_budget_badge_warn"))
			}
		})

		valCol := accent
		if alert {
			valCol = p.Danger
		} else if warn {
			valCol = p.Warning
		}
		ui.Text(c, val).FontSize(p.FS(19)).FontWeight(p.FW(700)).FontFeatures("tnum").
			TextColor(valCol).Direction(ui.LeftToRight).SingleLine()
		ui.Text(c, sub).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()

		if budgetLimit > 0 {
			barCol := p.Success
			if alert {
				barCol = p.Danger
			} else if warn {
				barCol = p.Warning
			}
			pctClamped := uikit.Clamp01Float32(float32(budgetPct / 100.0))
			ui.Column(c).FillWidth().Gap(3).Padding(2, 0, 0, 0).Children(func() {
				ui.Box(c).FillWidth().Height(5).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
					if pctClamped > 0 {
						ui.Box(c).WidthPercent(max(float32(4), pctClamped*100)).FillHeight().Radius(99).Background(barCol)
					}
				})
				ui.Text(c, i18n.Tf("t_cost_budget_bar_label", i18n.Args{
					"pct":   fmt.Sprintf("%.0f", budgetPct),
					"limit": formatUSD(budgetLimit),
				})).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(barCol).SingleLine()
			})
		}
	})
}

func (m *Module) renderCostQuotaRadarCard(c *ui.Context, p uikit.Palette, quotas []costledger.QuotaWindowStatus) {
	card := ui.Column(c.Key("cost-quota-card")).FillWidth().Padding(12, 14).Gap(10)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconBolt).Size(14, 14).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_cost_quota_gateway")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Spacer(c)
			ui.Text(c, i18n.T("t_cost_quota_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		})

		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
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

				ui.Column(c.Key("cost-q-"+qCopy.ID)).Grow(1).MinWidth(270).Padding(9, 11).Gap(6).
					Radius(8).Background(tileBg).Border(1, tileBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						uikit.RenderAgentIcon(c, p, qCopy.Provider, 18)
						ui.Text(c, qCopy.PlanLabel).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, winBadge)
						uikit.RenderTinyTag(c, p, statusBg, statusFg, statusLbl)
					})
					if qCopy.UncertainTokens > 0 {
						ui.Text(c, i18n.Tf("t_cost_quota_unknown", i18n.Args{"tokens": uikit.FormatTokens(qCopy.UncertainTokens)})).FontSize(p.FS(10.5)).TextColor(p.Warning)
					}

					pctClamped := uikit.Clamp01Float32(float32(qCopy.ProgressPct / 100.0))
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Box(c).Grow(1).Height(6).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
							if pctClamped > 0 {
								ui.Box(c).WidthPercent(max(float32(3), pctClamped*100)).FillHeight().Radius(99).Background(barCol)
							}
						})
						ui.Textf(c, "%.0f%%", math.Min(999, qCopy.ProgressPct)).Width(38).Shrink(0).
							FontSize(p.FS(11)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(statusFg).
							Direction(ui.LeftToRight).SingleLine()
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
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, usageTxt).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextSecondary).Grow(1).SingleLine()
						ui.Text(c, resetTxt).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0).SingleLine()
					})
				})
			}
		})
	})
}

func contributionLevelColors(p uikit.Palette) [5]ui.Color {
	if p.Dark {
		return [5]ui.Color{
			p.SurfaceSub,
			ui.Hex("#0E4429"),
			ui.Hex("#006D32"),
			ui.Hex("#26A641"),
			ui.Hex("#39D353"),
		}
	}
	return [5]ui.Color{
		p.SurfaceSub,
		ui.Hex("#BBE7CB"),
		ui.Hex("#6FD195"),
		ui.Hex("#2DA463"),
		ui.Hex("#16794B"),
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

func (m *Module) renderCostContributionCalendarCard(c *ui.Context, p uikit.Palette, st *costLedgerUIState, sum costledger.LedgerSummary) {
	cal := sum.Calendar
	numWeeks := 53
	if len(cal) > 0 {
		numWeeks = cal[len(cal)-1].WeekIndex + 1
	}
	levelCols := contributionLevelColors(p)

	card := ui.Column(c.Key("cost-cal-card")).FillWidth().Padding(12, 14).Gap(8)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(14, 14).TextColor(p.Success).Shrink(0)
			ui.Text(c, i18n.T("t_cost_cal_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_cost_cal_stats", i18n.Args{
				"active":  sum.ActiveDays,
				"streak":  sum.CurrentStreakDays,
				"longest": sum.LongestStreakDays,
			}))
			ui.Spacer(c)
			ui.Row(c).AlignItems(ui.Center).Gap(4).Direction(ui.LeftToRight).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("t_cost_cal_legend_less")).FontSize(p.FS(10)).TextColor(p.TextMuted)
				for lv := 0; lv < 5; lv++ {
					ui.Box(c).Size(10, 10).Radius(2.5).Background(levelCols[lv]).Border(0.5, p.Border)
				}
				ui.Text(c, i18n.T("t_cost_cal_legend_more")).FontSize(p.FS(10)).TextColor(p.TextMuted)
			})
		})

		ui.Row(c).FillWidth().Height(22).AlignItems(ui.Center).Gap(8).Children(func() {
			if st.HoverDayIndex >= 0 && st.HoverDayIndex < len(cal) {
				d := cal[st.HoverDayIndex]
				if d.Sessions > 0 || d.GatewayCalls > 0 || d.TotalTokens > 0 {
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_cost_cal_hover_detail", i18n.Args{
						"date":     d.Date,
						"sessions": d.Sessions,
						"calls":    d.GatewayCalls,
						"tokens":   uikit.FormatTokens(d.TotalTokens),
						"cost":     formatUSD(d.CostUSD),
					}))
				} else {
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_cost_cal_hover_empty", i18n.Args{"date": d.Date}))
				}
			} else {
				ui.Text(c, i18n.T("t_cost_cal_hover_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
			}
		})

		calBox := ui.Box(c.Key("cost-cal-canvas")).FillWidth().Height(112).Direction(ui.LeftToRight)
		if calBox.Hovered() && len(cal) > 0 {
			if px, py, ok := calBox.PointerPosition(); ok {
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
						for i := range cal {
							if cal[i].WeekIndex == col && cal[i].Weekday == row {
								found = i
								break
							}
						}
					}
				}
				st.HoverDayIndex = found
			}
		} else if st.HoverDayIndex != -1 {
			st.HoverDayIndex = -1
		}

		calSnap := append([]costledger.CalendarDay(nil), cal...)
		hoverIdx := st.HoverDayIndex
		hoverStroke := p.Text
		emptyBorder := p.Border.Alpha(0.55)

		calBox.Draw(func(pt *ui.Painter, r ui.Rect) {
			if len(calSnap) == 0 || r.W < 40 || r.H < 40 {
				return
			}
			cellSize, gap, ox, oy := calendarGridGeometry(r.W, r.H, numWeeks)
			step := cellSize + gap
			rad := float32(2.5)
			if cellSize < 7 {
				rad = 1.5
			}
			for i, day := range calSnap {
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
			ui.Row(c).FillWidth().Direction(ui.LeftToRight).AlignItems(ui.Center).Padding(0, 6).Children(func() {
				indices := []int{0, 73, 146, 219, 292, len(cal) - 1}
				for ti, idx := range indices {
					if ti > 0 {
						ui.Spacer(c)
					}
					lbl := cal[idx].Date
					if len(lbl) >= 7 {
						lbl = lbl[:7]
					}
					ui.Text(c, lbl).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
						FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				}
			})
		}
	})
}

func (m *Module) renderCostBreakdownCard(c *ui.Context, p uikit.Palette, st *costLedgerUIState, sum costledger.LedgerSummary) {
	q := strings.ToLower(strings.TrimSpace(m.query()))

	card := ui.Column(c.Key("cost-breakdown-card")).FillWidth().Padding(12, 14).Gap(9)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_cost_rank_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Spacer(c)
			if uikit.RenderToggleChip(c, p, "cost-dim-agent", i18n.Tf("t_cost_rank_tab_agent", i18n.Args{"count": len(sum.ByAgent)}), st.BreakdownTab == 0) {
				st.BreakdownTab = 0
			}
			if uikit.RenderToggleChip(c, p, "cost-dim-model", i18n.Tf("t_cost_rank_tab_model", i18n.Args{"count": len(sum.ByModel)}), st.BreakdownTab == 1) {
				st.BreakdownTab = 1
			}
			if uikit.RenderToggleChip(c, p, "cost-dim-project", i18n.Tf("t_cost_rank_tab_project", i18n.Args{"count": len(sum.ByProject)}), st.BreakdownTab == 2) {
				st.BreakdownTab = 2
			}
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
			ui.Text(c, i18n.T("t_cost_rank_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(10, 4)
			return
		}

		limit := len(filtered)
		if limit > 15 {
			limit = 15
		}
		ui.Column(c).Gap(6).Children(func() {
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

				ui.Row(c.Key(fmt.Sprintf("cost-rk-%d-%s", st.BreakdownTab, item.Key))).FillWidth().
					Padding(7, 10).Radius(8).Background(p.Canvas).Border(1, p.Border).AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Textf(c, "#%d", i+1).Width(26).FontSize(p.FS(11)).FontWeight(p.FW(700)).
						FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0).SingleLine()

					if st.BreakdownTab == 0 {
						uikit.RenderAgentIcon(c, p, item.Key, 20)
					}

					ui.Column(c).Width(216).Shrink(0).Gap(1).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
							lbl := firstNonEmpty(item.Label, item.Key)
							if st.BreakdownTab == 0 {
								lbl = firstNonEmpty(item.Label, shortAgentName(item.Key))
							}
							lblEl := ui.Text(c, lbl).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
							if st.BreakdownTab == 1 {
								lblEl.Font(p.Mono()).FontWeight(p.MonoFW(600)).Direction(ui.LeftToRight)
							}
							if st.BreakdownTab == 1 && item.Estimated {
								uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_cost_rank_badge_est"))
							}
						})
						if st.BreakdownTab == 2 && item.Key != "" {
							ui.Text(c, item.Key).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).
								TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
						} else {
							ui.Text(c, i18n.Tf("t_cost_rank_row_meta", i18n.Args{
								"sessions": item.Sessions,
								"calls":    item.GatewayCalls,
								"tokens":   uikit.FormatTokens(item.TotalTokens),
							})).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
						}
					})

					ui.Box(c).Grow(1).MinWidth(80).Height(7).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
						fillPct := max(float32(4), uikit.Clamp01Float32(ratio)*100)
						ui.Box(c).WidthPercent(fillPct).FillHeight().Radius(99).Background(barCol)
					})

					if item.CacheSavedUSD > 0 {
						uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_cost_rank_cache_saved", i18n.Args{
							"saved": formatUSD(item.CacheSavedUSD),
						}))
					}

					ui.Textf(c, "%.1f%%", item.SharePct).Width(46).Shrink(0).
						FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
					ui.Text(c, formatUSD(item.CostUSD)).Width(74).Shrink(0).
						FontSize(p.FS(12)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
				})
			}
		})
	})
}

func (m *Module) renderCostBudgetSettingsCard(c *ui.Context, p uikit.Palette, st *costLedgerUIState) {
	cfg := m.config()
	card := ui.Column(c.Key("cost-budget-card")).FillWidth().Padding(12, 14).Gap(9)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(p.Warning).Shrink(0)
			ui.Text(c, i18n.T("t_cost_budget_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Spacer(c)
			ui.Text(c, i18n.T("t_cost_budget_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		})

		ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("t_cost_budget_daily_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
				ui.Row(c).Width(96).Height(28).Padding(0, 8).Radius(7).Background(p.Input).Border(1, p.Border).
					AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
					inp := ui.TextInputBase(c.Key("cost-budget-daily"), &st.DailyBudgetDraft).
						Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder(i18n.T("t_cost_budget_placeholder")).Label(i18n.T("t_cost_budget_daily_label"))
					if inp.Shortcut(0, ui.KeyEnter) {
						m.applyCostBudgetDrafts()
					}
				})
			})

			ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("t_cost_budget_monthly_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
				ui.Row(c).Width(104).Height(28).Padding(0, 8).Radius(7).Background(p.Input).Border(1, p.Border).
					AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
					inp := ui.TextInputBase(c.Key("cost-budget-monthly"), &st.MonthlyBudgetDraft).
						Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder(i18n.T("t_cost_budget_placeholder")).Label(i18n.T("t_cost_budget_monthly_label"))
					if inp.Shortcut(0, ui.KeyEnter) {
						m.applyCostBudgetDrafts()
					}
				})
			})

			if uikit.RenderPrimaryAction(c, p, "cost-budget-save", uikit.IconCheck, i18n.T("t_cost_budget_btn_save")) {
				m.applyCostBudgetDrafts()
			}
			if cfg.BudgetDailyUSD > 0 || cfg.BudgetMonthlyUSD > 0 {
				if uikit.RenderPillButton(c, p, "cost-budget-clear", uikit.IconClose, i18n.T("t_cost_budget_btn_clear"), false) {
					m.setQuickBudgetPreset(0, 0)
				}
			}

			ui.Spacer(c)

			if uikit.RenderToggleChip(c, p, "cost-bp-5", "$5 / $100", cfg.BudgetDailyUSD == 5 && cfg.BudgetMonthlyUSD == 100) {
				m.setQuickBudgetPreset(5, 100)
			}
			if uikit.RenderToggleChip(c, p, "cost-bp-15", "$15 / $300", cfg.BudgetDailyUSD == 15 && cfg.BudgetMonthlyUSD == 300) {
				m.setQuickBudgetPreset(15, 300)
			}
			if uikit.RenderToggleChip(c, p, "cost-bp-50", "$50 / $1000", cfg.BudgetDailyUSD == 50 && cfg.BudgetMonthlyUSD == 1000) {
				m.setQuickBudgetPreset(50, 1000)
			}
		})

		if st.BudgetErr != "" {
			ui.Text(c, st.BudgetErr).FontSize(p.FS(11)).TextColor(p.Danger)
		}
	})
}

func (m *Module) renderCostPricingTableCard(c *ui.Context, p uikit.Palette, st *costLedgerUIState) {
	card := ui.Column(c.Key("cost-pricing-card")).FillWidth().Padding(12, 14).Gap(9)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			chev := uikit.IconChevronRight
			if st.PricingExpanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(c, chev).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
			ui.Icon(c, uikit.IconSliders).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_cost_pricing_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			if len(st.CustomPrices) > 0 {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_cost_pricing_custom_badge", i18n.Args{"count": len(st.CustomPrices)}))
			}
			ui.Spacer(c)
			if len(st.CustomPrices) > 0 {
				if uikit.RenderPillButton(c, p, "cost-price-reset-all", uikit.IconRefresh, i18n.T("t_cost_pricing_btn_reset_all"), false) && !st.PricingSaving {
					m.resetAllModelPrices()
				}
			}
			toggleLbl := i18n.T("t_cost_btn_pricing_open")
			if st.PricingExpanded {
				toggleLbl = i18n.T("t_cost_btn_pricing_close")
			}
			if uikit.RenderPillButton(c, p, "cost-price-toggle", uikit.IconEdit, toggleLbl, st.PricingExpanded) {
				st.PricingExpanded = !st.PricingExpanded
			}
		})

		if !st.PricingExpanded {
			return
		}

		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Row(c).Width(240).Height(28).Padding(0, 8).Gap(6).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("cost-price-search"), &st.PricingSearch).Grow(1).MinWidth(0).
					FontSize(p.FS(11.5)).TextColor(p.Text).
					Placeholder(i18n.T("t_cost_pricing_search_ph")).Label(i18n.T("t_cost_pricing_search_ph"))
			})
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "cost-price-add", uikit.IconPlus, i18n.T("t_cost_pricing_btn_add"), st.AddingCustomModel) {
				if st.AddingCustomModel {
					m.cancelEditModelPrice()
				} else {
					m.startAddCustomModelPrice()
				}
			}
		})

		if st.PricingErr != "" {
			ui.Text(c, st.PricingErr).FontSize(p.FS(11)).TextColor(p.Danger)
		}

		if st.AddingCustomModel {
			m.renderCostPricingEditorRow(c, p, st, "", true)
		}

		ui.Row(c).FillWidth().Padding(4, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_cost_pricing_col_model")).Grow(1).MinWidth(160).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, i18n.T("t_cost_pricing_col_input")).Width(68).Shrink(0).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, i18n.T("t_cost_pricing_col_output")).Width(68).Shrink(0).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, i18n.T("t_cost_pricing_col_cache_read")).Width(72).Shrink(0).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, i18n.T("t_cost_pricing_col_cache_write")).Width(72).Shrink(0).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, i18n.T("t_cost_pricing_col_reasoning")).Width(68).Shrink(0).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Box(c).Width(134).Shrink(0)
		})

		merged := costledger.MergedPricing(st.CustomPrices)
		filterQ := strings.ToLower(strings.TrimSpace(st.PricingSearch))
		if filterQ == "" {
			filterQ = strings.ToLower(strings.TrimSpace(m.query()))
		}
		matched := 0
		ui.Column(c).Gap(5).Children(func() {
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
					m.renderCostPricingEditorRow(c, p, st, mpCopy.Model, false)
					continue
				}
				ui.Row(c.Key("cost-pr-"+mpCopy.Model)).FillWidth().Padding(6, 10).Gap(8).Radius(7).
					Background(p.Canvas).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).MinWidth(160).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, mpCopy.Model).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
							TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
						if mpCopy.Provider != "" {
							uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, mpCopy.Provider)
						}
						if mpCopy.Custom {
							uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_cost_pricing_tag_custom"))
						}
					})
					ui.Textf(c, "$%.3g", mpCopy.InputPerM).Width(68).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
					ui.Textf(c, "$%.3g", mpCopy.OutputPerM).Width(68).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
					ui.Textf(c, "$%.3g", mpCopy.CacheReadPerM).Width(72).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Success).Direction(ui.LeftToRight).SingleLine()
					ui.Textf(c, "$%.3g", mpCopy.CacheWritePerM).Width(72).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
					ui.Textf(c, "$%.3g", mpCopy.ReasoningPerM).Width(68).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Purple).Direction(ui.LeftToRight).SingleLine()
					ui.Row(c).Width(134).Shrink(0).Gap(5).Justify(ui.End).AlignItems(ui.Center).Children(func() {
						if uikit.RenderPillButton(c, p, "cost-pe-"+mpCopy.Model, uikit.IconEdit, i18n.T("t_cost_pricing_btn_edit"), false) {
							m.startEditModelPrice(mpCopy)
						}
						if mpCopy.Custom {
							if uikit.RenderPillButton(c, p, "cost-prst-"+mpCopy.Model, uikit.IconRefresh, i18n.T("t_cost_pricing_btn_reset"), false) && !st.PricingSaving {
								m.resetSingleModelPrice(mpCopy.Model)
							}
						}
					})
				})
			}
		})
		if matched == 0 {
			ui.Text(c, i18n.T("t_cost_pricing_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(6, 4)
		}
	})
}

func (m *Module) renderCostPricingEditorRow(c *ui.Context, p uikit.Palette, st *costLedgerUIState, modelID string, isNew bool) {
	rowKey := "cost-pedit-new"
	if !isNew {
		rowKey = "cost-pedit-" + modelID
	}
	targetModel := modelID
	if isNew {
		targetModel = st.NewModelIDDraft
	}

	ui.Column(c.Key(rowKey)).FillWidth().Padding(9, 11).Gap(8).Radius(8).
		Background(p.AccentSoft).Border(1, p.AccentBorder).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			if isNew {
				ui.Row(c).Width(210).Height(28).Padding(0, 8).Radius(7).Background(p.Input).Border(1, p.BorderAccent).
					AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
					ui.TextInputBase(c.Key("cost-pe-newid"), &st.NewModelIDDraft).Grow(1).MinWidth(0).
						FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder(i18n.T("t_cost_pricing_new_model_ph")).Label(i18n.T("t_cost_pricing_col_model"))
				})
			} else {
				ui.Text(c, modelID).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoFW(700)).
					TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
			}
			ui.Spacer(c)
			if uikit.RenderPrimaryAction(c, p, rowKey+"-save", uikit.IconCheck, i18n.T("t_cost_pricing_btn_save")) && !st.PricingSaving {
				m.commitModelPriceEdit(targetModel, isNew)
			}
			if uikit.RenderPillButton(c, p, rowKey+"-cancel", uikit.IconClose, i18n.T("t_cost_pricing_btn_cancel"), false) {
				m.cancelEditModelPrice()
			}
		})

		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			renderCompactPriceField(c, p, rowKey+"-in", i18n.T("t_cost_pricing_col_input"), &st.EditInputStr, func() {
				m.commitModelPriceEdit(targetModel, isNew)
			})
			renderCompactPriceField(c, p, rowKey+"-out", i18n.T("t_cost_pricing_col_output"), &st.EditOutputStr, func() {
				m.commitModelPriceEdit(targetModel, isNew)
			})
			renderCompactPriceField(c, p, rowKey+"-cr", i18n.T("t_cost_pricing_col_cache_read"), &st.EditCacheReadStr, func() {
				m.commitModelPriceEdit(targetModel, isNew)
			})
			renderCompactPriceField(c, p, rowKey+"-cw", i18n.T("t_cost_pricing_col_cache_write"), &st.EditCacheWriteStr, func() {
				m.commitModelPriceEdit(targetModel, isNew)
			})
			renderCompactPriceField(c, p, rowKey+"-rs", i18n.T("t_cost_pricing_col_reasoning"), &st.EditReasonStr, func() {
				m.commitModelPriceEdit(targetModel, isNew)
			})
		})
	})
}

func renderCompactPriceField(c *ui.Context, p uikit.Palette, key, label string, val *string, onEnter func()) {
	ui.Column(c).Width(104).Shrink(0).Gap(2).Children(func() {
		ui.Text(c, label).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
		ui.Row(c).FillWidth().Height(26).Padding(0, 7).Radius(6).Background(p.Input).Border(1, p.Border).
			AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
			inp := ui.TextInputBase(c.Key(key), val).Grow(1).MinWidth(0).
				FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Label(label)
			if inp.Shortcut(0, ui.KeyEnter) && onEnter != nil {
				onEnter()
			}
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
