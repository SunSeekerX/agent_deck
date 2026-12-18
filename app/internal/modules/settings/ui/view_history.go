package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func historyCategoryMatches(filter, cat string) bool {
	flt := strings.ToLower(strings.TrimSpace(filter))
	if flt == "" || flt == "all" {
		return true
	}
	c := strings.ToLower(strings.TrimSpace(cat))
	switch flt {
	case "agent_config", "config", "raw":
		return c == "config" || c == "raw" || c == "agent_config"
	case "mcp_sync", "mcp":
		return c == "mcp" || c == "mcp_sync"
	case "rule_edit", "rule":
		return c == "rule" || c == "rule_edit" || c == "skill"
	case "gateway_route", "gateway":
		return c == "gateway" || c == "gateway_route"
	case "rollback":
		return c == "rollback"
	default:
		return c == flt
	}
}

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
		if !historyCategoryMatches(flt, r.Category) {
			continue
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

func (m *Controller) hasActiveHistoryFilter() bool {
	if flt := strings.TrimSpace(m.historyFilter); flt != "" && flt != "all" {
		return true
	}
	if m.host != nil && m.host.ActiveModule() == host.ModuleHistory && strings.TrimSpace(m.host.Query()) != "" {
		return true
	}
	return false
}

func historyCategoryMeta(cat string, p uikit.Palette) (string, s.Color, s.Color) {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case "config", "raw", "agent_config":
		return i18n.T("t_history_filter_config"), p.AccentSoft, p.Accent
	case "mcp", "mcp_sync":
		return i18n.T("t_history_filter_mcp"), p.CyanSoft, p.Cyan
	case "rule", "rule_edit", "skill":
		return i18n.T("t_history_filter_rule"), p.SuccessSoft, p.Success
	case "gateway", "gateway_route":
		return i18n.T("t_history_filter_gateway"), p.WarningSoft, p.Warning
	case "account":
		return i18n.T("t_history_filter_account"), p.AccentSoft, p.Accent
	case "wintweak":
		return i18n.T("t_history_filter_wintweak"), p.CyanSoft, p.Cyan
	case "remote":
		return i18n.T("t_history_filter_remote"), p.SurfaceSub, p.TextSecondary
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
		m.historyRevealKey = ""
		m.selectedChangeID = list[0].ID
		return &list[0]
	}
	return nil
}

func (m *Controller) renderHistoryModule(p uikit.Palette) {
	cleanupMenuOpen := ui.NewSignal(false)

	ui.Show(func() bool {
		m.historyRev.Track()
		return !m.shutDown
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			// 1. 顶部操作行放置在稳定外层作用域（确保「清理 ▾」弹出菜单锚点永不因列表变化而卸载）
			ui.Row().Style(s.Padding(10, 18, 6, 18), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(180), s.Align(s.Center), s.Gap(8)).Children(func() {
					type histCountKey struct {
						count  int
						total  int
						locale string
					}
					ui.DynamicOn(func() histCountKey {
						m.historyRev.Track()
						uikit.TrackQuery()
						return histCountKey{
							count:  len(m.filteredChangeLogs()),
							total:  len(m.changeLogs),
							locale: i18n.Active(),
						}
					}, func(ck histCountKey) {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_history_badge_total", i18n.Args{"count": ck.count}))
					})
				})

				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					// 多选批量删除切换按钮
					batchBtn := ui.ButtonBase().Key("hist-batch-toggle").Style(
						s.MinHeight(28), s.Padding(4, 10), s.Radius(p.ControlRadius),
						s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.BorderWidth(1), uikit.ControlMotion,
						s.Background(func() s.Color {
							m.historyRev.Track()
							if m.historySelectMode {
								return p.AccentSoft
							}
							return p.SurfaceSub.Alpha(0.76)
						}),
						s.BorderColor(func() s.Color {
							m.historyRev.Track()
							if m.historySelectMode {
								return p.AccentBorder.Alpha(0.55)
							}
							return s.Transparent
						}),
						s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border)),
					).Disabled(func() bool {
						m.historyRev.Track()
						return !m.historyCanDelete() || m.historyDeleteBusy || len(m.changeLogs) == 0
					}).Label(i18n.T("t_history_btn_multi_select"))
					batchBtn.Children(func() {
						ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(13, 13), s.NoShrink(true), s.TextColor(func() s.Color {
							m.historyRev.Track()
							if m.historySelectMode {
								return p.Accent
							}
							return p.TextSecondary
						}))
						ui.Text(func() string {
							m.historyRev.Track()
							_ = i18n.Active()
							if m.historySelectMode {
								return i18n.T("t_history_batch_done")
							}
							return i18n.T("t_history_btn_multi_select")
						}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.SingleLine(true), s.TextColor(func() s.Color {
							m.historyRev.Track()
							if m.historySelectMode {
								return p.Accent
							}
							return p.TextSecondary
						}))
					})
					batchBtn.OnClick(uikit.Action(func() {
						m.toggleHistorySelectMode()
					}))

					// 「清理 ▾」稳定外层 PopoverMenuButton：打开时实时统计各类可清理条数
					cleanBtn := ui.ButtonBase().Key("hist-cleanup-menu").Style(
						s.MinHeight(28), s.Padding(4, 10), s.Radius(p.ControlRadius),
						s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.BorderWidth(1), uikit.ControlMotion,
						s.Background(func() s.Color {
							if cleanupMenuOpen.Get() {
								return p.DangerSoft
							}
							return p.SurfaceSub.Alpha(0.76)
						}),
						s.BorderColor(func() s.Color {
							if cleanupMenuOpen.Get() {
								return p.Danger.Alpha(0.45)
							}
							return s.Transparent
						}),
						s.Hover(s.Background(p.DangerSoft.Alpha(0.75)), s.BorderColor(p.Danger.Alpha(0.35))),
					).Disabled(func() bool {
						m.historyRev.Track()
						return !m.historyCanDelete() || m.historyDeleteBusy || len(m.changeLogs) == 0
					}).Label(i18n.T("t_history_btn_cleanup"))
					cleanBtn.Children(func() {
						ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(13, 13), s.NoShrink(true), s.TextColor(func() s.Color {
							if cleanupMenuOpen.Get() {
								return p.Danger
							}
							return p.TextSecondary
						}))
						ui.Text(func() string {
							m.historyRev.Track()
							_ = i18n.Active()
							return i18n.T("t_history_btn_cleanup")
						}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.SingleLine(true), s.TextColor(func() s.Color {
							if cleanupMenuOpen.Get() {
								return p.Danger
							}
							return p.TextSecondary
						}))
						ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11.5, 11.5), s.NoShrink(true), s.TextColor(p.TextMuted))
					})
					cleanBtn.PopoverMenuButton(func(menu *ui.Menu) {
						filteredIDs := m.historyFilteredIDs()
						hasFilter := m.hasActiveHistoryFilter()
						older7 := m.historyOlderThanIDs(7 * 24 * time.Hour)
						older30 := m.historyOlderThanIDs(30 * 24 * time.Hour)
						invalidIDs := m.historyNonRollbackableIDs()
						total := len(m.changeLogs)

						if hasFilter {
							menu.Item(i18n.Tf("t_history_cleanup_filtered", i18n.Args{"count": len(filteredIDs)})).
								Icon(uikit.MenuIconForSVG(uikit.IconTrash)).
								Disabled(len(filteredIDs) == 0).
								OnClick(uikit.Action(func() {
									m.requestDeleteFilteredChangeLogs()
								}))
						}
						menu.Item(i18n.Tf("t_history_cleanup_older_days", i18n.Args{"days": 7, "count": len(older7)})).
							Icon(uikit.MenuIconForSVG(uikit.IconClock)).
							Disabled(len(older7) == 0).
							OnClick(uikit.Action(func() {
								m.requestDeleteOlderChangeLogs(7)
							}))
						menu.Item(i18n.Tf("t_history_cleanup_older_days", i18n.Args{"days": 30, "count": len(older30)})).
							Icon(uikit.MenuIconForSVG(uikit.IconClock)).
							Disabled(len(older30) == 0).
							OnClick(uikit.Action(func() {
								m.requestDeleteOlderChangeLogs(30)
							}))
						menu.Item(i18n.Tf("t_history_cleanup_invalid", i18n.Args{"count": len(invalidIDs)})).
							Icon(uikit.MenuIconForSVG(uikit.IconEraser)).
							Disabled(len(invalidIDs) == 0).
							OnClick(uikit.Action(func() {
								m.requestDeleteNonRollbackableChangeLogs()
							}))
						menu.Separator()
						menu.Item(i18n.Tf("t_history_cleanup_clear_all", i18n.Args{"count": total})).
							Icon(uikit.MenuIconForSVG(uikit.IconTrash)).
							Disabled(total == 0).
							Danger().
							OnClick(uikit.Action(func() {
								m.requestClearAllChangeLogs()
							}))
					}, ui.PopoverMenuButtonOptions{Open: cleanupMenuOpen})

					uikit.RenderPillButton(p, "hist-refresh", uikit.IconRefresh, i18n.T("t_common_refresh"), false, func() {
						m.reloadChangeLogsAsync(false)
						m.historyRev.Bump()
					})

					ui.DynamicOn(func() struct {
						mask   bool
						locale string
					} {
						m.historyRev.Track()
						return struct {
							mask   bool
							locale string
						}{m.privacyMask(), i18n.Active()}
					}, func(pk struct {
						mask   bool
						locale string
					}) {
						uikit.RenderPrivacyToggleButton(p, "hist-privacy", pk.mask, true, m.togglePrivacyMask)
					})
				})
			})

			// 2. 分类筛选芯片行
			type histFilterKey struct {
				filter string
				locale string
			}
			ui.DynamicOn(func() histFilterKey {
				m.historyRev.Track()
				return histFilterKey{
					filter: m.historyFilter,
					locale: i18n.Active(),
				}
			}, func(k histFilterKey) {
				ui.Row().Style(s.Padding(0, 18, 10, 18), s.Gap(6), s.Wrap(true), s.Align(s.Center), s.NoShrink(true)).Children(func() {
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
						active := k.filter == ctID || (k.filter == "" && ctID == "all")
						uikit.RenderToggleChip(p, "hist-cat-"+ctID, i18n.T(ct.labelKey), active, func() {
							m.relockHistory()
							m.historyFilter = ctID
							m.historyRev.Bump()
						})
					}
				})
			})

			// 3. 多选批量删除操作条（仅在开启多选模式时显现）
			ui.Show(func() bool {
				m.historyRev.Track()
				return m.historySelectMode && len(m.changeLogs) > 0
			}, func() {
				type batchBarKey struct {
					selCount   int
					totalShown int
					busy       bool
					locale     string
				}
				ui.DynamicOn(func() batchBarKey {
					m.historyRev.Track()
					uikit.TrackQuery()
					list := m.filteredChangeLogs()
					return batchBarKey{
						selCount:   m.historySelectedCountFor(list),
						totalShown: len(list),
						busy:       m.historyDeleteBusy,
						locale:     i18n.Active(),
					}
				}, func(bk batchBarKey) {
					ui.Row().Style(
						s.Width(s.Fill), s.NoShrink(true), s.Padding(7, 18), s.Gap(8), s.Align(s.Center), s.Wrap(true),
						s.Background(p.AccentSoft.Alpha(0.45)), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0),
					).Children(func() {
						ui.Text(i18n.Tf("t_history_batch_selected_count", i18n.Args{
							"selected": bk.selCount,
							"total":    bk.totalShown,
						})).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Text))
						ui.Spacer()
						uikit.RenderPillButton(p, "hist-sel-all", nil, i18n.T("t_history_batch_select_all"), false, func() {
							m.selectAllFilteredHistory()
						}).Disabled(bk.totalShown == 0 || bk.selCount == bk.totalShown || bk.busy)
						uikit.RenderPillButton(p, "hist-sel-none", nil, i18n.T("t_history_batch_clear_sel"), false, func() {
							m.clearSelectedHistoryIDs()
						}).Disabled(bk.selCount == 0 || bk.busy)
						uikit.RenderDangerAction(p, "hist-sel-del", uikit.IconTrash, i18n.Tf("t_history_batch_delete_btn", i18n.Args{"count": bk.selCount}), func() {
							m.requestDeleteSelectedChangeLogs()
						}).Disabled(bk.selCount == 0 || bk.busy)
					})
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
				hasRecords := len(m.filteredChangeLogs()) > 0
				if !hasRecords {
					m.historyRevealKey = ""
				}
				return hasRecords
			}, func() {
				type histListKey struct {
					count       int
					firstID     string
					lastID      string
					filter      string
					query       string
					privacyMask bool
					locale      string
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
					deleteBusy  bool
					privacyMask bool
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
								count:       len(list),
								firstID:     firstID,
								lastID:      lastID,
								filter:      m.historyFilter,
								query:       q,
								privacyMask: m.privacyMask(),
								locale:      i18n.Active(),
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
							masked := m.privacyMask()
							k := histDetailKey{
								selID:       sel.ID,
								snapReady:   snapOK,
								snapExists:  st.Exists,
								snapHasBase: st.HasBase,
								diffLayout:  m.historyDiffLayout,
								diffWrap:    m.historyDiffWrap,
								deleteBusy:  m.historyDeleteBusy,
								privacyMask: masked,
								locale:      i18n.Active(),
							}
							var full *historyFullDiffEntry
							if choice, _, hasChoice := m.selectedHistoryDiffChoice(*sel); hasChoice {
								k.diffTarget = choice.TargetPath
								cacheKey := historyDiffCacheKey(sel.ID, choice.TargetPath)
								if cached, ok := m.historyFullDiffCache[cacheKey]; ok && cached.Masked == masked {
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
	recCopy := rec
	btn := ui.ButtonBase().Key("hist-item-"+recID).Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Radius(9),
		s.Justify(s.Start), s.Align(s.Start), s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			m.historyRev.Track()
			if m.historySelectMode && m.historySelectedIDs[recID] {
				return p.AccentSoft.Alpha(0.55)
			}
			if recID == m.selectedChangeID {
				return p.CardSelected
			}
			return p.Card
		}),
		s.BorderColor(func() s.Color {
			m.historyRev.Track()
			if m.historySelectMode && m.historySelectedIDs[recID] {
				return p.Accent
			}
			if recID == m.selectedChangeID {
				return p.Accent
			}
			return p.Border
		}),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	).Label(actionText)

	btn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
			// 多选模式勾选指示框（仅在多选模式下显示，零额外列表重建）
			ui.Show(func() bool {
				m.historyRev.Track()
				return m.historySelectMode
			}, func() {
				ui.Box().Style(
					uikit.SizeAttr(16, 16), s.Radius(4), s.Margin(2, 0, 0, 0), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1.5),
					s.Background(func() s.Color {
						m.historyRev.Track()
						if m.historySelectedIDs[recID] {
							return p.Accent
						}
						return p.SurfaceSub
					}),
					s.BorderColor(func() s.Color {
						m.historyRev.Track()
						if m.historySelectedIDs[recID] {
							return p.Accent
						}
						return p.BorderStrong
					}),
				).Children(func() {
					ui.Show(func() bool {
						m.historyRev.Track()
						return m.historySelectedIDs[recID]
					}, func() {
						ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), s.TextColor(p.AccentText))
					})
				})
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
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
					ui.Text(m.maskHistorySummary(rec)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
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
	})

	btn.ContextMenu(func(menu *ui.Menu) {
		if recCopy.TargetPath != "" {
			menu.Item(i18n.T("t_history_copy_target_path")).
				Icon(uikit.MenuIconForSVG(uikit.IconCopy)).
				OnClick(uikit.Action(func() {
					m.copyToClipboard(i18n.T("t_history_copy_target_path"), recCopy.TargetPath)
				}))
		}
		if m.historyRecordRollbackable(recCopy) {
			menu.Item(i18n.T("t_history_btn_rollback")).
				Icon(uikit.MenuIconForSVG(uikit.IconHistory)).
				OnClick(uikit.Action(func() {
					m.promptRollbackChangeRecord(recCopy, actionText)
				}))
		}
		if recCopy.TargetPath != "" || m.historyRecordRollbackable(recCopy) {
			menu.Separator()
		}
		menu.Item(i18n.T("t_history_btn_delete")).
			Icon(uikit.MenuIconForSVG(uikit.IconTrash)).
			Disabled(!m.historyCanDelete() || m.historyDeleteBusy).
			Danger().
			OnClick(uikit.Action(func() {
				m.requestDeleteSingleChangeLog(recCopy)
			}))
	})

	btn.OnClick(uikit.Action(func() {
		if m.historySelectMode {
			m.toggleHistorySelectID(recID)
		}
		if m.selectedChangeID != recID {
			m.relockHistory()
			m.selectedChangeID = recID
			m.historyRev.Bump()
		}
	}))
}

func (m *Controller) promptRollbackChangeRecord(recCopy appcfg.ChangeRecord, actionText string) {
	if m.host != nil {
		m.host.Confirm(host.ConfirmSpec{
			Title: i18n.T("t_history_confirm_rollback_title"),
			Message: i18n.Tf("t_history_confirm_rollback_msg", i18n.Args{
				"file":   filepath.Base(recCopy.TargetPath),
				"time":   m.formatDateTimeWithTZ(recCopy.Timestamp),
				"action": actionText,
			}),
			Details:      m.maskPath(recCopy.TargetPath),
			ConfirmLabel: i18n.T("t_history_confirm_rollback_btn"),
			Danger:       true,
			OnConfirm:    func() { m.rollbackChangeRecordAsync(recCopy) },
		})
	} else {
		m.rollbackChangeRecordAsync(recCopy)
	}
}

func (m *Controller) renderChangeLogDetail(p uikit.Palette, rec appcfg.ChangeRecord) {
	catLbl, catBg, catFg := historyCategoryMeta(rec.Category, p)
	actionText := changeActionLabel(rec)
	snapStatus, snapReady := m.ensureHistorySnapChecked(rec)
	fullEntry := m.ensureHistoryFullDiff(rec)

	// 1. 顶部紧凑元数据卡（固定置顶不随 Diff 滚动消失，确保路径复制、回退与删除随时可达）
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
			ui.Text(m.maskHistorySummary(rec)).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
		}
		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			if rec.AgentName != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.Text, rec.AgentName)
			}
			if rec.EnvLabel != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, m.maskEnvLabel(rec.EnvLabel))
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
					m.promptRollbackChangeRecord(rec, actionText)
				})
			}
			if snapReady && snapStatus.HasBase && rec.AgentID != "" && rec.TargetPath != "" {
				uikit.RenderPillButton(p, "hist-base-"+rec.ID, uikit.IconRefresh, i18n.T("t_history_btn_restore_baseline"), false, func() {
					recCopy := rec
					if m.host != nil {
						m.host.Confirm(host.ConfirmSpec{
							Title:        i18n.T("t_history_confirm_baseline_title"),
							Message:      i18n.Tf("t_history_confirm_baseline_msg", i18n.Args{"file": filepath.Base(recCopy.TargetPath)}),
							Details:      m.maskPath(recCopy.TargetPath),
							ConfirmLabel: i18n.T("t_history_confirm_baseline_btn"),
							Danger:       true,
							OnConfirm: func() {
								m.restoreBaselineAsync(recCopy.AgentID, recCopy.AgentName, recCopy.EnvID, recCopy.EnvLabel, recCopy.TargetPath)
							},
						})
					}
				})
			}
			if m.historyCanDelete() {
				recCopy := rec
				uikit.RenderDangerAction(p, "hist-del-"+rec.ID, uikit.IconTrash, i18n.T("t_history_btn_delete"), func() {
					m.requestDeleteSingleChangeLog(recCopy)
				}).Disabled(m.historyDeleteBusy)
			}
		})
		if rec.TargetPath != "" {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(5, 9), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Icon(uikit.IconRules).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(m.maskPath(rec.TargetPath)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				uikit.RenderCopyIconButton(p, "hist-cp-path", i18n.T("t_history_copy_target_path"), rec.TargetPath, m.copyToClipboard)
			})
		}
	})

	// 2. 占满剩余全部空间的独立窗口内滚动 Diff 面板（支持快照完整差异 + 差异小地图 + 上下处跳转 + 统一/分栏切换 + 摘要小地图）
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
		// 固定 Diff 工具栏：标题、精确行数统计、差异跳转/小地图、完整/摘要切换、统一/分栏/换行与复制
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

			if !m.privacyMask() && full != nil && hasPreview {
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
				if full.Viewer != nil {
					uikit.RenderDiffHunkNav(full.Viewer, p, "hist-diff")
				}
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
			} else if mode == "preview" && hasPreview {
				ui.DynamicOn(func() struct {
					vis    bool
					locale string
				} {
					_ = uikit.EditorMinimapRev().Get()
					return struct {
						vis    bool
						locale string
					}{uikit.EditorMinimapVisible(), i18n.Active()}
				}, func(mk struct {
					vis    bool
					locale string
				}) {
					uikit.RenderToggleChip(p, "hist-sum-minimap", i18n.T("t_editor_minimap_label"), mk.vis, func() {
						uikit.ToggleEditorMinimap()
					})
				})
			}

			if mode != "counts" && (hasPreview || (full != nil && full.Available)) {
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
						m.relockHistory()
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
		if (mode == "preview" || mode == "counts") && full != nil && full.Ready && !full.Available && full.ErrKey != "" {
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Gap(7), s.Align(s.Center), s.Background(p.WarningSoft)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.NoShrink(true), s.TextColor(p.Warning))
				ui.Text(i18n.T(full.ErrKey)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
			})
		}

		// 独立窗口内滚动视口：不撑高外层容器，确保滚轮/滚动条始终在 Diff 卡片内顺滑滚动
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			if mode == "full" {
				m.renderChangeLogFullDiffBody(p, rec, choice.TargetPath, full, hasPreview && !m.privacyMask())
				return
			}
			if mode == "counts" {
				m.renderProtectedHistoryPreview(p, rec, full)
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
		msg := m.maskFreeText(full.ErrRaw)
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
	uikit.RenderDiffWithMinimap(full.Viewer, p, uikit.DiffMinimapOptions{
		Key: fmt.Sprintf("hist-full-diff-%s-%s-%d", rec.ID, targetPath, m.historyDiffLayout),
	})
}

// 临时查看只在当前记录和当前文件的挂载期内有效。原始摘要不进入默认预览。
func (m *Controller) renderProtectedHistoryPreview(p uikit.Palette, rec appcfg.ChangeRecord, full *historyFullDiffEntry) {
	choice, _, _ := m.selectedHistoryDiffChoice(rec)
	key := historyDiffCacheKey(rec.ID, choice.TargetPath)
	hasPreview := strings.TrimSpace(rec.DiffPreview) != ""
	canCompare := full != nil && full.Available && !full.Identical
	ui.DynamicOn(func() bool {
		m.historyRelock.Get()
		return m.historyRevealKey == key
	}, func(open bool) {
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			if open {
				ui.Text(i18n.T("t_privacy_pill_off")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning), s.Grow(1))
				uikit.RenderPillButton(p, "hist-relock", uikit.IconEyeOff, i18n.T("t_history_diff_hide_preview"), false, func() {
					m.relockHistory()
				})
			} else {
				ui.Text(i18n.T("t_history_diff_counts_only")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1))
				if hasPreview || canCompare {
					uikit.RenderPillButton(p, "hist-reveal", uikit.IconEye, i18n.T("t_history_diff_reveal_preview"), false, func() {
						m.historyRevealKey = key
						m.historyRelock.Bump()
					})
				}
			}
		})
		if !open {
			return
		}
		if hasPreview {
			m.renderChangeLogSummaryDiffBody(p, rec)
		} else if canCompare {
			if label := historyDiffSourceBadge(full.CompareKind); label != "" {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, label)
			}
			raw := &editor.DiffState{Old: editor.NewBuffer(full.OldText), New: editor.NewBuffer(full.NewText), Layout: m.historyDiffLayout, Wrap: m.historyDiffWrap, KeepScrollbars: true}
			uikit.RenderDiffWithMinimap(raw, p, uikit.DiffMinimapOptions{Key: "hist-local-diff-" + rec.ID})
		}
	})
}

func (m *Controller) maskHistorySummary(rec appcfg.ChangeRecord) string {
	return maskHistoryRecordSummary(rec, m.privacyMask())
}

// maskHistoryRecordSummary 在隐私模式下同时遮蔽历史摘要中的邮箱/URL/密钥与账号类记录中的非邮箱用户名/ID（兼容全部 16 语种与跨语言历史记录）。
func maskHistoryRecordSummary(rec appcfg.ChangeRecord, masked bool) string {
	raw := rec.Summary
	if !masked || strings.TrimSpace(raw) == "" {
		return raw
	}
	out := raw
	isAccountRec := strings.EqualFold(strings.TrimSpace(rec.Category), "account") ||
		strings.EqualFold(strings.TrimSpace(rec.ActionCode), "oauth_switch")
	if isAccountRec {
		out = maskAccountTokenInSummary(out)
	}
	return privacy.MaskFreeText(out)
}

func maskAccountTokenInSummary(summary string) string {
	// 1. 优先按当前激活语言及英语回退的官方模板精确提取 {account} 槽位
	const (
		acctSentinel = "\x00ACCT\x00"
		planSentinel = "\x00PLAN\x00"
		cntSentinel  = "\x00CNT\x00"
	)
	templates := []string{
		i18n.Tf("t_err_account_changelog_summary", i18n.Args{"account": acctSentinel, "plan": planSentinel, "count": cntSentinel}),
		i18n.Tf("t_accounts_changelog_switch_summary", i18n.Args{"account": acctSentinel, "plan": planSentinel}),
		"Switched account to " + acctSentinel + " (" + planSentinel + ", updated " + cntSentinel + " credential files)",
		"Switched local account to " + acctSentinel + " (" + planSentinel + ")",
	}
	for _, tpl := range templates {
		if masked, ok := maskAccountByTemplate(summary, tpl, acctSentinel, planSentinel); ok {
			return masked
		}
	}
	// 未识别的旧语言模板不能靠词序猜测账号，避免把用户名当成说明文字。
	return i18n.T("t_err_account_changelog_action") + " · ***"
}

func maskAccountByTemplate(summary, tpl, acctSentinel, planSentinel string) (string, bool) {
	acctIdx := strings.Index(tpl, acctSentinel)
	if acctIdx < 0 {
		return "", false
	}
	prefix := tpl[:acctIdx]
	restTpl := tpl[acctIdx+len(acctSentinel):]
	nextVar := strings.Index(restTpl, planSentinel)
	suffix := restTpl
	if nextVar >= 0 {
		suffix = restTpl[:nextVar]
	}
	if !strings.HasPrefix(summary, prefix) {
		return "", false
	}
	afterPrefix := summary[len(prefix):]
	if suffix == "" {
		if strings.TrimSpace(afterPrefix) == "" {
			return "", false
		}
		return prefix + privacy.MaskAccount(afterPrefix), true
	}
	endIdx := strings.Index(afterPrefix, suffix)
	if endIdx <= 0 {
		return "", false
	}
	acct := afterPrefix[:endIdx]
	return prefix + privacy.MaskAccount(acct) + afterPrefix[endIdx:], true
}

func (m *Controller) ensureHistorySummaryEditor(rec appcfg.ChangeRecord, p uikit.Palette) *editor.State {
	displayDiff := rec.DiffPreview
	if m.historySummaryEditor != nil && m.historySummaryRecID == rec.ID && m.historySummaryText == displayDiff {
		m.historySummaryEditor.SoftWrap = m.historyDiffWrap
		m.historySummaryEditor.LineBackgrounds = buildHistorySummaryLineBackgrounds(displayDiff, p)
		return m.historySummaryEditor
	}
	buf := editor.NewBuffer(displayDiff)
	if lang := editor.LanguageForText("patch.diff", displayDiff); lang != nil {
		buf.SetLanguage(lang)
	}
	ed := &editor.State{
		Buffer:          buf,
		ReadOnly:        true,
		SoftWrap:        m.historyDiffWrap,
		KeepScrollbars:  true,
		NoFolding:       true,
		NoIndentGuides:  true,
		LineBackgrounds: buildHistorySummaryLineBackgrounds(displayDiff, p),
	}
	m.historySummaryRecID = rec.ID
	m.historySummaryText = displayDiff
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
	uikit.RenderEditorWithMinimap(ed, p, uikit.EditorMinimapOptions{
		Key:                 "hist-summary-ed-" + rec.ID,
		FontOffset:          -1,
		SkipAutoGlobalPrefs: true,
	})
}
