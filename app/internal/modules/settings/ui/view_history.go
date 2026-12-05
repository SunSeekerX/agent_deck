package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func (m *Controller) filteredChangeLogs() []appcfg.ChangeRecord {
	q := ""
	if m.host != nil && m.host.ActiveModule() == host.ModuleHistory {
		q = strings.ToLower(strings.TrimSpace(m.host.Query()))
	}
	flt := m.historyFilter
	if flt == "" {
		flt = "all"
	}
	out := make([]appcfg.ChangeRecord, 0, len(m.changeLogs))
	for _, r := range m.changeLogs {
		if flt != "all" {
			if flt == "rollback" && r.Category != "rollback" {
				continue
			} else if flt != "rollback" && r.Category != flt {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(r.Action + " " + r.AgentName + " " + r.AgentID + " " + r.EnvLabel + " " + r.TargetPath + " " + r.Summary)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func historyCategoryMeta(cat string, p uikit.Palette) (string, ui.Color, ui.Color) {
	switch cat {
	case "config", "raw", "agent_config":
		return i18n.T("t_history_filter_config"), p.AccentSoft, p.Accent
	case "mcp", "mcp_sync":
		return i18n.T("t_history_filter_mcp"), p.CyanSoft, p.Cyan
	case "rule", "rule_edit":
		return i18n.T("t_history_filter_rule"), p.SuccessSoft, p.Success
	case "gateway", "gateway_route":
		return i18n.T("t_history_filter_gateway"), p.WarningSoft, p.Warning
	case "rollback":
		return i18n.T("t_history_filter_rollback"), p.DangerSoft, p.Danger
	default:
		return i18n.T("t_about_deps_cat_other"), p.SurfaceSub, p.TextSecondary
	}
}

func (m *Controller) renderHistoryModule(c *ui.Context, p uikit.Palette) {
	list := m.filteredChangeLogs()

	var selected *appcfg.ChangeRecord
	for i := range list {
		if list[i].ID == m.selectedChangeID {
			selected = &list[i]
			break
		}
	}
	if selected == nil && len(list) > 0 {
		m.selectedChangeID = list[0].ID
		selected = &list[0]
	}

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// 顶部标题与操作栏
		ui.Row(c).Padding(12, 18).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_history_header_title")).FontSize(p.FS(17)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_history_badge_total", i18n.Args{"count": len(list)}))
				})
				ui.Text(c, i18n.T("t_nav_module_history_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if uikit.RenderPillButton(c, p, "hist-refresh", uikit.IconRefresh, i18n.T("t_common_refresh"), false) {
					m.reloadChangeLogsAsync(false)
				}
			})
		})

		// 分类筛选胶囊条
		ui.Row(c).Padding(0, 18, 10, 18).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			cats := []struct {
				id       string
				labelKey string
			}{
				{"all", "t_common_all"},
				{"agent_config", "t_history_filter_config"},
				{"mcp_sync", "t_history_filter_mcp"},
				{"rule_edit", "t_history_filter_rule"},
				{"gateway_route", "t_history_filter_gateway"},
				{"rollback", "t_history_filter_rollback"},
			}
			for _, ct := range cats {
				active := m.historyFilter == ct.id || (m.historyFilter == "" && ct.id == "all")
				if uikit.RenderToggleChip(c, p, "hist-cat-"+ct.id, i18n.T(ct.labelKey), active) {
					m.historyFilter = ct.id
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		if len(list) == 0 {
			ui.Column(c).Grow(1).Center().Gap(10).Padding(32).Children(func() {
				ui.Box(c).Size(48, 48).Radius(14).Background(p.SurfaceSub).Center().Children(func() {
					ui.Icon(c, uikit.IconHistory).Size(24, 24).TextColor(p.TextMuted)
				})
				ui.Text(c, i18n.T("t_history_empty_title")).FontSize(p.FS(14)).FontWeight(p.FW(600)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_history_empty_hint")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
			})
			return
		}

		// 主从分栏
		ui.Row(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Width(360).Shrink(0).FillHeight().Background(p.Rail).BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
				ui.List(c.Key("hist-list"), &m.historyList, len(list), func(i int) {
					m.renderChangeLogListItem(c, p, list[i])
				}).Fill().Padding(10).Gap(6)
			})

			ui.Scroll(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				ui.Column(c).Selectable().FillWidth().Padding(18, 22, 24, 22).Gap(14).Children(func() {
					if selected != nil {
						m.renderChangeLogDetail(c, p, *selected)
					}
				})
			})
		})
	})
}

func changeActionLabel(rec appcfg.ChangeRecord) string {
	code := strings.TrimSpace(rec.ActionCode)
	if code == "" {
		code = appcfg.NormalizeActionCode(rec.Action, rec.Category)
	}
	fallback := firstNonEmpty(rec.Action, rec.Category)
	if code != "" {
		return i18n.Lookup("t_history_action_"+code, fallback)
	}
	return fallback
}

func (m *Controller) renderChangeLogListItem(c *ui.Context, p uikit.Palette, rec appcfg.ChangeRecord) {
	selected := rec.ID == m.selectedChangeID
	catLbl, catBg, catFg := historyCategoryMeta(rec.Category, p)
	actionText := changeActionLabel(rec)
	btn := ui.ButtonBase(c.Key("hist-item-"+rec.ID)).FillWidth().Padding(10, 12).Radius(9).
		Justify(ui.Start).AlignItems(ui.Start).Cursor(ui.CursorPointer).Label(actionText)
	if selected {
		btn.Background(p.CardSelected).Border(1.5, p.Accent)
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}

	btn.Children(func() {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				uikit.RenderTinyTag(c, p, catBg, catFg, catLbl)
				if rec.AgentName != "" {
					ui.Text(c, rec.AgentName).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
				}
				ui.Spacer(c)
				ui.Text(c, m.formatDateTime(rec.Timestamp)).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			})
			ui.Text(c, actionText).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			if rec.Summary != "" {
				ui.Text(c, rec.Summary).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				if rec.TargetPath != "" {
					ui.Text(c, filepath.Base(rec.TargetPath)).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine()
				}
				if rec.AddedLines > 0 {
					ui.Text(c, fmt.Sprintf("+%d", rec.AddedLines)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Success)
				}
				if rec.RemovedLines > 0 {
					ui.Text(c, fmt.Sprintf("-%d", rec.RemovedLines)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Danger)
				}
			})
		})
	})
	if btn.Clicked() {
		m.selectedChangeID = rec.ID
	}
}

func (m *Controller) renderChangeLogDetail(c *ui.Context, p uikit.Palette, rec appcfg.ChangeRecord) {
	catLbl, catBg, catFg := historyCategoryMeta(rec.Category, p)
	actionText := changeActionLabel(rec)
	snapStatus, snapReady := m.ensureHistorySnapChecked(rec)

	// 顶部信息卡
	ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(p.CardRadius).Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			uikit.RenderBadge(c, p, catBg, catFg, catLbl)
			ui.Text(c, actionText).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
			ui.Text(c, m.formatDateTimeWithTZ(rec.Timestamp)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
		})
		if rec.Summary != "" {
			ui.Text(c, rec.Summary).FontSize(p.FS(12.5)).TextColor(p.TextSecondary)
		}
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if rec.AgentName != "" {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.Text, rec.AgentName)
			}
			if rec.EnvLabel != "" {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, rec.EnvLabel)
			}
			if !snapReady {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_common_loading"))
			} else if snapStatus.Exists {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_history_tag_rollbackable"))
			} else if rec.CanRollback {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_history_badge_no_snapshot"))
			}
		})
		if rec.TargetPath != "" {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Padding(6, 9).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				ui.Icon(c, uikit.IconRules).Size(12.5, 12.5).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, rec.TargetPath).FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
				uikit.RenderCopyIconButton(c, p, "hist-cp-path", i18n.T("t_history_copy_target_path"), rec.TargetPath, m.copyToClipboard)
			})
		}

		// 回滚与还原初始基准操作栏
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			canRB := rec.CanRollback && (!snapReady || snapStatus.Exists)
			if canRB {
				if uikit.RenderPrimaryAction(c, p, "hist-rb-"+rec.ID, uikit.IconHistory, i18n.T("t_history_btn_rollback")) {
					recCopy := rec
					if m.host != nil {
						m.host.Confirm(host.ConfirmSpec{
							Title: i18n.T("t_history_confirm_rollback_title"),
							Message: i18n.Tf("t_history_confirm_rollback_msg", i18n.Args{
								"file":   filepath.Base(recCopy.TargetPath),
								"time":   m.formatDateTimeWithTZ(recCopy.Timestamp),
								"action": actionText,
							}),
							Details:      recCopy.TargetPath,
							ConfirmLabel: i18n.T("t_history_confirm_rollback_btn"),
							Danger:       true,
							OnConfirm:    func() { m.rollbackChangeRecordAsync(recCopy) },
						})
					} else {
						m.rollbackChangeRecordAsync(recCopy)
					}
				}
			}
			if snapReady && snapStatus.HasBase && rec.AgentID != "" && rec.TargetPath != "" {
				if uikit.RenderPillButton(c, p, "hist-base-"+rec.ID, uikit.IconRefresh, i18n.T("t_history_btn_restore_baseline"), false) {
					recCopy := rec
					if m.host != nil {
						m.host.Confirm(host.ConfirmSpec{
							Title:        i18n.T("t_history_confirm_baseline_title"),
							Message:      i18n.Tf("t_history_confirm_baseline_msg", i18n.Args{"file": filepath.Base(recCopy.TargetPath)}),
							Details:      recCopy.TargetPath,
							ConfirmLabel: i18n.T("t_history_confirm_baseline_btn"),
							Danger:       true,
							OnConfirm: func() {
								m.restoreBaselineAsync(recCopy.AgentID, recCopy.AgentName, recCopy.EnvID, recCopy.EnvLabel, recCopy.TargetPath)
							},
						})
					}
				}
			}
		})
	})

	// 差异预览区
	if strings.TrimSpace(rec.DiffPreview) != "" {
		ui.Column(c).FillWidth().Padding(14, 16).Gap(8).Radius(p.CardRadius).Background(p.Card).Border(1, p.Border).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, i18n.T("t_history_diff_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
				if rec.AddedLines > 0 {
					uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, fmt.Sprintf("+%d", rec.AddedLines))
				}
				if rec.RemovedLines > 0 {
					uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, fmt.Sprintf("-%d", rec.RemovedLines))
				}
			})
			ui.Column(c).FillWidth().Padding(10, 12).Gap(2).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				for idx, line := range strings.Split(rec.DiffPreview, "\n") {
					col := p.TextSecondary
					bg := ui.Transparent
					if strings.HasPrefix(line, "+") {
						col = p.Success
						bg = p.SuccessSoft.Alpha(0.35)
					} else if strings.HasPrefix(line, "-") {
						col = p.Danger
						bg = p.DangerSoft.Alpha(0.35)
					}
					ui.Box(c.Key(fmt.Sprintf("diff-%s-%d", rec.ID, idx))).FillWidth().Padding(1, 6).Radius(3).Background(bg).Children(func() {
						ui.Text(c, line).Font(p.Mono()).FontSize(p.FS(11)).TextColor(col)
					})
				}
			})
		})
	}
}
