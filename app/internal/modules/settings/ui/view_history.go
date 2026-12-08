package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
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

func historyCategoryMeta(cat string, p uikit.Palette) (string, s.Color, s.Color) {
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

func (m *Controller) resolveSelectedChangeLog(list []appcfg.ChangeRecord) *appcfg.ChangeRecord {
	for i := range list {
		if list[i].ID == m.selectedChangeID {
			return &list[i]
		}
	}
	if len(list) > 0 {
		m.selectedChangeID = list[0].ID
		return &list[0]
	}
	return nil
}

func (m *Controller) renderHistoryModule(p uikit.Palette) {
	ui.Show(func() bool {
		m.historyRev.Track()
		return !m.shutDown
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			// 顶部标题、计数徽标与分类筛选条
			type histHeaderKey struct {
				count  int
				filter string
				query  string
				locale string
			}
			ui.DynamicOn(func() histHeaderKey {
				m.historyRev.Track()
				uikit.TrackQuery()
				q := ""
				if m.host != nil && m.host.ActiveModule() == host.ModuleHistory {
					q = strings.ToLower(strings.TrimSpace(m.host.Query()))
				}
				return histHeaderKey{
					count:  len(m.filteredChangeLogs()),
					filter: m.historyFilter,
					query:  q,
					locale: i18n.Active(),
				}
			}, func(k histHeaderKey) {
				ui.Row().Style(s.Padding(10, 18, 6, 18), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Row().Style(s.Grow(1), s.MinWidth(180), s.Align(s.Center), s.Gap(8)).Children(func() {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_history_badge_total", i18n.Args{"count": k.count}))
					})
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						uikit.RenderPillButton(p, "hist-refresh", uikit.IconRefresh, i18n.T("t_common_refresh"), false, func() {
							m.reloadChangeLogsAsync(false)
							m.historyRev.Bump()
						})
					})
				})

				ui.Row().Style(s.Padding(0, 18, 10, 18), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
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
						ctID := ct.id
						active := m.historyFilter == ctID || (m.historyFilter == "" && ctID == "all")
						uikit.RenderToggleChip(p, "hist-cat-"+ctID, i18n.T(ct.labelKey), active, func() {
							m.historyFilter = ctID
							m.historyRev.Bump()
						})
					}
				})
			})

			ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

			ui.Show(func() bool {
				m.historyRev.Track()
				uikit.TrackQuery()
				return len(m.filteredChangeLogs()) == 0
			}, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(32)).Children(func() {
					ui.Box().Style(uikit.SizeAttr(48, 48), s.Radius(14), s.Background(p.SurfaceSub), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
					})
					ui.Text(i18n.T("t_history_empty_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					ui.Text(i18n.T("t_history_empty_hint")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
				})
			})

			// 主从分栏：左侧列表不因 selectedChangeID 重建，右侧固定顶部摘要卡 + 独立窗口内滚动 Diff 面板
			ui.Show(func() bool {
				m.historyRev.Track()
				uikit.TrackQuery()
				return len(m.filteredChangeLogs()) > 0
			}, func() {
				type histListKey struct {
					count   int
					firstID string
					lastID  string
					filter  string
					query   string
					locale  string
				}
				type histDetailKey struct {
					selID       string
					snapReady   bool
					snapExists  bool
					snapHasBase bool
					diffTarget  string
					fullReady   bool
					fullLoading bool
					fullAvail   bool
					fullIdent   bool
					fullViewer  *editor.DiffState
					fullErrKey  string
					fullErrRaw  string
					diffMode    string
					diffLayout  editor.DiffLayout
					diffWrap    bool
					locale      string
				}
				ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
					ui.Column().Style(s.Width(350), s.NoShrink(true), s.Height(s.Fill), s.Background(p.Rail), s.BorderColor(p.Divider), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical())).Children(func() {
						ui.DynamicOn(func() histListKey {
							m.historyRev.Track()
							uikit.TrackQuery()
							list := m.filteredChangeLogs()
							var firstID, lastID string
							if len(list) > 0 {
								firstID = list[0].ID
								lastID = list[len(list)-1].ID
							}
							q := ""
							if m.host != nil && m.host.ActiveModule() == host.ModuleHistory {
								q = strings.ToLower(strings.TrimSpace(m.host.Query()))
							}
							return histListKey{
								count:   len(list),
								firstID: firstID,
								lastID:  lastID,
								filter:  m.historyFilter,
								query:   q,
								locale:  i18n.Active(),
							}
						}, func(_ histListKey) {
							list := m.filteredChangeLogs()
							_ = m.resolveSelectedChangeLog(list)
							ui.List(list, func(r appcfg.ChangeRecord) string { return r.ID }, func(r appcfg.ChangeRecord, _ ui.ListRow) {
								m.renderChangeLogListItem(p, r)
							}).Key("hist-list").
								Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10), s.Gap(6))
						})
					})

					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() histDetailKey {
							m.historyRev.Track()
							uikit.TrackQuery()
							list := m.filteredChangeLogs()
							sel := m.resolveSelectedChangeLog(list)
							if sel == nil {
								return histDetailKey{locale: i18n.Active()}
							}
							st, snapOK := m.historySnapCache[sel.ID]
							k := histDetailKey{
								selID:       sel.ID,
								snapReady:   snapOK,
								snapExists:  st.Exists,
								snapHasBase: st.HasBase,
								diffLayout:  m.historyDiffLayout,
								diffWrap:    m.historyDiffWrap,
								locale:      i18n.Active(),
							}
							var full *historyFullDiffEntry
							if choice, _, hasChoice := m.selectedHistoryDiffChoice(*sel); hasChoice {
								k.diffTarget = choice.TargetPath
								cacheKey := historyDiffCacheKey(sel.ID, choice.TargetPath)
								if cached, ok := m.historyFullDiffCache[cacheKey]; ok {
									full = cached
									k.fullReady = cached.Ready
									k.fullLoading = cached.Loading
									k.fullAvail = cached.Available
									k.fullIdent = cached.Identical
									k.fullViewer = cached.Viewer
									k.fullErrKey = cached.ErrKey
									k.fullErrRaw = cached.ErrRaw
								} else if m.historyFullDiffBusy[cacheKey] {
									k.fullLoading = true
									full = &historyFullDiffEntry{RecordID: sel.ID, TargetPath: choice.TargetPath, Loading: true}
								}
							}
							k.diffMode = m.effectiveHistoryDiffMode(*sel, full)
							return k
						}, func(_ histDetailKey) {
							list := m.filteredChangeLogs()
							sel := m.resolveSelectedChangeLog(list)
							if sel == nil {
								return
							}
							ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Height(s.Fill), s.MinHeight(0), s.Padding(14, 18), s.Gap(10)).Children(func() {
								m.renderChangeLogDetail(p, *sel)
							})
						})
					})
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

func (m *Controller) renderChangeLogListItem(p uikit.Palette, rec appcfg.ChangeRecord) {
	catLbl, catBg, catFg := historyCategoryMeta(rec.Category, p)
	actionText := changeActionLabel(rec)
	recID := rec.ID
	btn := ui.ButtonBase().Key("hist-item-"+recID).Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Radius(9),
		s.Justify(s.Start), s.Align(s.Start), s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			m.historyRev.Track()
			if recID == m.selectedChangeID {
				return p.CardSelected
			}
			return p.Card
		}),
		s.BorderColor(func() s.Color {
			m.historyRev.Track()
			if recID == m.selectedChangeID {
				return p.Accent
			}
			return p.Border
		}),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	).Label(actionText)

	btn.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				uikit.RenderTinyTag(p, catBg, catFg, catLbl)
				if rec.AgentName != "" {
					ui.Text(rec.AgentName).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
				}
				ui.Spacer()
				ui.Text(m.formatDateTime(rec.Timestamp)).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			})

			ui.Text(actionText).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			if rec.Summary != "" {
				ui.Text(rec.Summary).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				if rec.TargetPath != "" {
					ui.Text(filepath.Base(rec.TargetPath)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				}
				if rec.AddedLines > 0 {
					ui.Textf("+%d", rec.AddedLines).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.Success))
				}
				if rec.RemovedLines > 0 {
					ui.Textf("-%d", rec.RemovedLines).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.Danger))
				}
			})
		})
	})
	btn.OnClick(uikit.Action(func() {
		if m.selectedChangeID != recID {
			m.selectedChangeID = recID
			if m.historySummaryEditor != nil {
				m.historySummaryEditor.SetScrollY(0)
			}
			m.historyRev.Bump()
		}
	}))
}

func (m *Controller) renderChangeLogDetail(p uikit.Palette, rec appcfg.ChangeRecord) {
	catLbl, catBg, catFg := historyCategoryMeta(rec.Category, p)
	actionText := changeActionLabel(rec)
	snapStatus, snapReady := m.ensureHistorySnapChecked(rec)
	fullEntry := m.ensureHistoryFullDiff(rec)

	// 1. 顶部紧凑元数据卡（固定置顶不随 Diff 滚动消失，确保路径复制与一键回退随时可达）
	ui.Column().Selectable().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(12, 14), s.Gap(8),
		s.Radius(p.CardRadius), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			uikit.RenderBadge(p, catBg, catFg, catLbl)
			ui.Text(actionText).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(140))
			ui.Text(m.formatDateTimeWithTZ(rec.Timestamp)).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		if rec.Summary != "" {
			ui.Text(rec.Summary).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
		}
		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			if rec.AgentName != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.Text, rec.AgentName)
			}
			if rec.EnvLabel != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, rec.EnvLabel)
			}
			if !snapReady {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_common_loading"))
			} else if snapStatus.Exists {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_history_tag_rollbackable"))
			} else if rec.CanRollback {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_history_badge_no_snapshot"))
			}
			ui.Spacer()
			canRB := rec.CanRollback && (!snapReady || snapStatus.Exists)
			if canRB {
				uikit.RenderPrimaryAction(p, "hist-rb-"+rec.ID, uikit.IconHistory, i18n.T("t_history_btn_rollback"), func() {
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
				})
			}
			if snapReady && snapStatus.HasBase && rec.AgentID != "" && rec.TargetPath != "" {
				uikit.RenderPillButton(p, "hist-base-"+rec.ID, uikit.IconRefresh, i18n.T("t_history_btn_restore_baseline"), false, func() {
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
				})
			}
		})
		if rec.TargetPath != "" {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(5, 9), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Icon(uikit.IconRules).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(rec.TargetPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				uikit.RenderCopyIconButton(p, "hist-cp-path", i18n.T("t_history_copy_target_path"), rec.TargetPath, m.copyToClipboard)
			})
		}
	})

	// 2. 占满剩余全部空间的独立窗口内滚动 Diff 面板（支持快照完整差异 + 统一/分栏切换 + 虚拟化摘要滚动）
	m.renderChangeLogDiffWindow(p, rec, fullEntry)
}

func historyDiffSourceBadge(kind string) string {
	switch kind {
	case "next_snapshot":
		return i18n.T("t_history_diff_src_next_snap")
	case "current_file":
		return i18n.T("t_history_diff_src_current_file")
	case "deleted_file":
		return i18n.T("t_history_diff_src_deleted_file")
	default:
		return ""
	}
}

func (m *Controller) renderChangeLogDiffWindow(p uikit.Palette, rec appcfg.ChangeRecord, full *historyFullDiffEntry) {
	choice, choices, hasChoices := m.selectedHistoryDiffChoice(rec)
	mode := m.effectiveHistoryDiffMode(rec, full)
	hasPreview := strings.TrimSpace(rec.DiffPreview) != ""

	addCount, delCount := rec.AddedLines, rec.RemovedLines
	if mode == "full" && full != nil && full.Available && !full.Identical {
		addCount, delCount = full.AddedLines, full.RemovedLines
	}

	ui.Column().Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Radius(p.CardRadius), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip),
	).Children(func() {
		// 固定 Diff 工具栏：标题、精确行数统计、完整/摘要切换、统一/分栏/换行与复制
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(6), s.Align(s.Center), s.Wrap(true),
			s.Background(p.SurfaceSub.Alpha(0.5)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_history_diff_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			if addCount > 0 {
				uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, fmt.Sprintf("+%d", addCount))
			}
			if delCount > 0 {
				uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, fmt.Sprintf("-%d", delCount))
			}
			if mode == "full" && full != nil {
				if srcLbl := historyDiffSourceBadge(full.CompareKind); srcLbl != "" {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, srcLbl)
				}
			}

			ui.Spacer()

			if full != nil && hasPreview {
				uikit.RenderToggleChip(p, "hist-diff-full-"+rec.ID, i18n.T("t_history_diff_mode_full"), mode == "full", func() {
					if m.historyDiffModeOverride == nil {
						m.historyDiffModeOverride = map[string]string{}
					}
					m.historyDiffModeOverride[rec.ID] = "full"
					m.historyRev.Bump()
				})
				uikit.RenderToggleChip(p, "hist-diff-sum-"+rec.ID, i18n.T("t_history_diff_mode_summary"), mode == "preview", func() {
					if m.historyDiffModeOverride == nil {
						m.historyDiffModeOverride = map[string]string{}
					}
					m.historyDiffModeOverride[rec.ID] = "preview"
					m.historyRev.Bump()
				})
			}

			if mode == "full" && full != nil && full.Available && !full.Identical {
				uikit.RenderToggleChip(p, "hist-diff-unified", i18n.T("t_codews_ext_diff_unified"), m.historyDiffLayout == editor.DiffUnified, func() {
					if m.historyDiffLayout != editor.DiffUnified {
						m.historyDiffLayout = editor.DiffUnified
						rebuildHistoryDiffViewer(full, m.historyDiffLayout, m.historyDiffWrap)
						m.historyRev.Bump()
					}
				})
				uikit.RenderToggleChip(p, "hist-diff-split", i18n.T("t_codews_ext_diff_split"), m.historyDiffLayout == editor.DiffSplit, func() {
					if m.historyDiffLayout != editor.DiffSplit {
						m.historyDiffLayout = editor.DiffSplit
						rebuildHistoryDiffViewer(full, m.historyDiffLayout, m.historyDiffWrap)
						m.historyRev.Bump()
					}
				})
				uikit.RenderToggleChip(p, "hist-diff-wrap", i18n.T("t_agents_raw_soft_wrap"), m.historyDiffWrap, func() {
					m.historyDiffWrap = !m.historyDiffWrap
					if full.Viewer != nil {
						full.Viewer.Wrap = m.historyDiffWrap
						full.Viewer.Refresh()
					}
					m.historyRev.Bump()
				})
			}

			if hasPreview || (full != nil && full.Available) {
				ui.DynamicOn(func() bool {
					m.historyRev.Track()
					return full != nil && full.Copying
				}, func(copying bool) {
					label := i18n.T("t_common_copy")
					if copying {
						label = i18n.T("t_common_loading")
					}
					uikit.RenderPillButton(p, "hist-diff-copy-"+rec.ID, uikit.IconCopy, label, false, func() {
						m.copyHistoryDiff(rec, full, mode)
					}).Disabled(copying)
				})
			}
		})

		// 即使当前文件缺失历史版本，其他文件仍可单独查看。
		if hasChoices && len(choices) > 1 {
			ui.Row().Style(
				s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 12), s.Gap(5), s.Wrap(true), s.Align(s.Center),
				s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				for idx, c := range choices {
					cTarget := c.TargetPath
					uikit.RenderToggleChip(p, fmt.Sprintf("hist-file-%s-%d", rec.ID, idx), c.Label, cTarget == choice.TargetPath, func() {
						if m.historyFullDiffFile == nil {
							m.historyFullDiffFile = map[string]string{}
						}
						m.historyFullDiffFile[rec.ID] = cTarget
						if m.historyDiffModeOverride == nil {
							m.historyDiffModeOverride = map[string]string{}
						}
						m.historyDiffModeOverride[rec.ID] = "full"
						m.historyRev.Bump()
					})
				}
			})
		}
		if mode == "preview" && full != nil && full.Ready && !full.Available && full.ErrKey != "" {
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(7), s.Align(s.Center), s.Background(p.WarningSoft)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.NoShrink(true), s.TextColor(p.Warning))
				ui.Text(i18n.T(full.ErrKey)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
			})
		}

		// 独立窗口内滚动视口：不撑高外层容器，确保滚轮/滚动条始终在 Diff 卡片内顺滑滚动
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			if mode == "full" {
				m.renderChangeLogFullDiffBody(p, rec, choice.TargetPath, full, hasPreview)
				return
			}
			m.renderChangeLogSummaryDiffBody(p, rec)
		})
	})
}

func (m *Controller) renderChangeLogFullDiffBody(p uikit.Palette, rec appcfg.ChangeRecord, targetPath string, full *historyFullDiffEntry, hasPreview bool) {
	if full == nil || full.Loading {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(24)).Children(func() {
			uikit.RenderLoadingDots("hist-diff-loading", p.Accent, 4)
			ui.Text(i18n.T("t_history_diff_full_loading")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
		})
		return
	}
	if !full.Available {
		msg := full.ErrRaw
		if full.ErrKey != "" {
			msg = i18n.T(full.ErrKey)
		}
		if msg == "" {
			msg = i18n.T("t_history_diff_empty")
		}
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24)).Children(func() {
			ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(22, 22), s.TextColor(p.Warning))
			ui.Text(msg).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			if hasPreview {
				uikit.RenderPillButton(p, "hist-diff-fallback-sum", uikit.IconDiff, i18n.T("t_history_diff_mode_summary"), false, func() {
					if m.historyDiffModeOverride == nil {
						m.historyDiffModeOverride = map[string]string{}
					}
					m.historyDiffModeOverride[rec.ID] = "preview"
					m.historyRev.Bump()
				})
			}
		})
		return
	}
	if full.Identical || full.Viewer == nil {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24)).Children(func() {
			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(22, 22), s.TextColor(p.Success))
			ui.Text(i18n.T("t_history_detail_already_matches_snap")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			if hasPreview {
				uikit.RenderPillButton(p, "hist-diff-view-sum", uikit.IconDiff, i18n.T("t_history_diff_mode_summary"), false, func() {
					if m.historyDiffModeOverride == nil {
						m.historyDiffModeOverride = map[string]string{}
					}
					m.historyDiffModeOverride[rec.ID] = "preview"
					m.historyRev.Bump()
				})
			}
		})
		return
	}

	full.Viewer.Layout = m.historyDiffLayout
	full.Viewer.Wrap = m.historyDiffWrap
	diffHost := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Direction(ui.LeftToRight)
	uikit.AttachDiffFont(full.Viewer, p, 0, diffHost)
	diffHost.Children(func() {
		editor.DiffView(full.Viewer).Key(fmt.Sprintf("hist-full-diff-%s-%s-%d", rec.ID, targetPath, m.historyDiffLayout)).Style(s.Grow(1), s.Width(s.Fill))
	})
}

func (m *Controller) ensureHistorySummaryEditor(rec appcfg.ChangeRecord, p uikit.Palette) *editor.State {
	if m.historySummaryEditor != nil && m.historySummaryRecID == rec.ID && m.historySummaryText == rec.DiffPreview {
		m.historySummaryEditor.SoftWrap = m.historyDiffWrap
		m.historySummaryEditor.LineBackgrounds = buildHistorySummaryLineBackgrounds(rec.DiffPreview, p)
		return m.historySummaryEditor
	}
	buf := editor.NewBuffer(rec.DiffPreview)
	if lang := editor.LanguageForText("patch.diff", rec.DiffPreview); lang != nil {
		buf.SetLanguage(lang)
	}
	ed := &editor.State{
		Buffer:          buf,
		ReadOnly:        true,
		SoftWrap:        m.historyDiffWrap,
		KeepScrollbars:  true,
		NoFolding:       true,
		NoIndentGuides:  true,
		LineBackgrounds: buildHistorySummaryLineBackgrounds(rec.DiffPreview, p),
	}
	m.historySummaryRecID = rec.ID
	m.historySummaryText = rec.DiffPreview
	m.historySummaryEditor = ed
	return ed
}

func buildHistorySummaryLineBackgrounds(diffText string, p uikit.Palette) []editor.LineBackground {
	lines := strings.Split(diffText, "\n")
	var out []editor.LineBackground
	addBg := p.SuccessSoft.Alpha(0.38)
	delBg := p.DangerSoft.Alpha(0.38)
	hunkBg := p.AccentSoft.Alpha(0.28)
	for i, ln := range lines {
		var col s.Color
		switch {
		case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
			col = addBg
		case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
			col = delBg
		case strings.HasPrefix(ln, "@@"):
			col = hunkBg
		default:
			continue
		}
		if n := len(out); n > 0 && out[n-1].Last == i-1 && out[n-1].Color == col {
			out[n-1].Last = i
			continue
		}
		out = append(out, editor.LineBackground{First: i, Last: i, Color: col})
	}
	return out
}

func (m *Controller) renderChangeLogSummaryDiffBody(p uikit.Palette, rec appcfg.ChangeRecord) {
	if strings.TrimSpace(rec.DiffPreview) == "" {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(24)).Children(func() {
			ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(22, 22), s.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_history_diff_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
		})
		return
	}

	ed := m.ensureHistorySummaryEditor(rec, p)
	uikit.AttachEditorFont(ed, p, -1)
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Direction(ui.LeftToRight).Children(func() {
		editor.View(ed).Key("hist-summary-ed-"+rec.ID).Style(s.Grow(1), s.Width(s.Fill))
	})
}
