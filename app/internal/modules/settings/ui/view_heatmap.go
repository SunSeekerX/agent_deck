package ui

import (
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func heatmapModuleLabel(mod string) string {
	switch strings.ToLower(strings.TrimSpace(mod)) {
	case "agents":
		return i18n.T("t_nav_module_agents")
	case "accounts":
		return i18n.T("t_nav_module_accounts")
	case "sessions":
		return i18n.T("t_nav_module_sessions")
	case "chat":
		return i18n.T("t_nav_module_chat")
	case "terminal":
		return i18n.T("t_nav_module_terminal")
	case "code", "workspace":
		return i18n.T("t_codews_mode_workbench")
	case "ssh":
		return i18n.T("t_nav_module_ssh")
	case "sftp":
		return i18n.T("t_nav_module_sftp")
	case "gateway":
		return i18n.T("t_nav_module_gateway")
	case "mcp":
		return i18n.T("t_nav_module_mcp")
	case "rules":
		return i18n.T("t_nav_module_rules")
	case "env":
		return i18n.T("t_nav_module_env")
	case "network":
		return i18n.T("t_nav_module_network")
	case "disk":
		return i18n.T("t_nav_module_disk")
	case "wintweak":
		return i18n.T("t_nav_module_wintweak")
	case "commands":
		return i18n.T("t_nav_module_commands")
	case "quickstart":
		return i18n.T("t_nav_module_quickstart")
	case "supported":
		return i18n.T("t_nav_module_supported")
	case "history":
		return i18n.T("t_nav_module_history")
	case "settings":
		return i18n.T("t_settings_title")
	case "heatmap":
		return i18n.T("t_nav_module_heatmap")
	default:
		return mod
	}
}

// renderHeatmapModule 渲染「功能使用热力图与角色画像」主视图（纯核心 telemetry，不依赖任何兄弟业务域）
func (m *Controller) renderHeatmapModule(p uikit.Palette) {
	if m.telemetry == nil {
		m.initTelemetry()
	}

	ui.Show(func() bool {
		m.heatmapRev.Track()
		return !m.shutDown
	}, func() {
		ui.ScrollView().Key("heatmap-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(16, 20, 26, 20), s.Gap(14)).Children(func() {
				// 顶部标题、采集开关与操作按钮
				type hmTopKey struct {
					role     string
					enabled  bool
					total    int64
					today    int64
					pending  int
					uploadMs string
					locale   string
				}
				ui.DynamicOn(func() hmTopKey {
					m.heatmapRev.Track()
					cfg := m.cfg()
					snap := m.cachedTelemetrySnapshot()
					return hmTopKey{
						role:     cfg.NormalizedUserRole(),
						enabled:  cfg.Telemetry.Enabled,
						total:    snap.TotalEvents,
						today:    snap.TodayEvents,
						pending:  snap.PendingQueueLen,
						uploadMs: m.telemetryLastUploadMsg,
						locale:   i18n.Active(),
					}
				}, func(_ hmTopKey) {
					cfg := m.cfg()
					snap := m.cachedTelemetrySnapshot()

					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Row().Style(s.Grow(1), s.MinWidth(180), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(i18n.T("t_heatmap_header_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T(roleTitleKeyFor(cfg.NormalizedUserRole())))
						})
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
							en := cfg.Telemetry.Enabled
							ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Padding(4, 9), s.Radius(99), s.Background(p.SurfaceSub)).Children(func() {
								ui.Text(i18n.T("t_heatmap_toggle_collect")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
								enSig := uikit.BindBool(&en, func(v bool) {
									m.updateConfig(func(c *appcfg.Config) { c.Telemetry.Enabled = v })
									if m.telemetry != nil {
										m.telemetry.SetEnabled(v)
										m.invalidateTelemetrySnapCache()
									}
									m.saveConfigAsync()
									m.heatmapRev.Bump()
								})
								ui.Switch(enSig, "").Key("hm-enable").Label(i18n.T("t_heatmap_toggle_collect"))
							})
							uikit.RenderPillButton(p, "hm-role-switch", uikit.IconSparkle, i18n.T("t_heatmap_feat_role_select"), false, func() {
								m.OpenRoleOnboarding()
							})
							uikit.RenderPillButton(p, "hm-export", uikit.IconDownload, i18n.T("t_heatmap_btn_export"), false, func() {
								m.exportTelemetryJSONAsync()
								uikit.MarkScopedUpdate()
							})
							uikit.RenderDangerAction(p, "hm-clear", uikit.IconTrash, i18n.T("t_heatmap_btn_clear"), func() {
								if m.host != nil {
									m.host.Confirm(host.ConfirmSpec{
										Title:        i18n.T("t_heatmap_clear_title"),
										Message:      i18n.T("t_heatmap_clear_msg"),
										ConfirmLabel: i18n.T("t_heatmap_btn_clear"),
										Danger:       true,
										OnConfirm: func() {
											if m.telemetry != nil {
												_ = m.telemetry.Clear()
												m.invalidateTelemetrySnapCache()
											}
											m.heatmapRev.Bump()
											m.pushToast(i18n.T("t_heatmap_toast_cleared"), "", "success")
										},
									})
								} else if m.telemetry != nil {
									_ = m.telemetry.Clear()
									m.invalidateTelemetrySnapCache()
									m.heatmapRev.Bump()
								}
								uikit.MarkScopedUpdate()
							})
						})
					})

					// KPI 概览条
					var totalDwell int64
					var topMod string
					var topModSec int64
					for mod, v := range snap.ModuleDwellSec {
						totalDwell += v
						if v > topModSec {
							topModSec = v
							topMod = mod
						}
					}
					dwellSub := i18n.T("t_heatmap_dwell_empty")
					if topMod != "" {
						dwellSub = fmt.Sprintf("%s: %s", i18n.T("t_heatmap_kpi_top_module"), heatmapModuleLabel(topMod))
					}
					ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
						uikit.RenderMetricTile(p, i18n.T("t_heatmap_kpi_total"), fmt.Sprintf("%d", snap.TotalEvents),
							fmt.Sprintf("%s: %d", i18n.T("t_heatmap_kpi_today"), snap.TodayEvents), p.Accent)
						uikit.RenderMetricTile(p, i18n.T("t_heatmap_kpi_features"), fmt.Sprintf("%d", len(snap.Features)),
							i18n.T("t_heatmap_rank_hint"), p.Cyan)
						uikit.RenderMetricTile(p, i18n.T("t_heatmap_dwell_title"), formatDwellDuration(totalDwell),
							dwellSub, p.Success)
						uikit.RenderMetricTile(p, i18n.T("t_heatmap_kpi_pending"), fmt.Sprintf("%d", snap.PendingQueueLen),
							firstNonEmpty(m.telemetryLastUploadMsg, i18n.T("t_heatmap_local_only")), p.Text)
					})
				})

				// 分类筛选与功能热度排行 + 24h 与模块停留时长
				type hmChartsKey struct {
					cat      string
					total    int64
					featCnt  int
					dwellCnt int
					tz       string
					locale   string
				}
				ui.DynamicOn(func() hmChartsKey {
					m.heatmapRev.Track()
					snap := m.cachedTelemetrySnapshot()
					return hmChartsKey{
						cat:      m.heatmapCategory,
						total:    snap.TotalEvents,
						featCnt:  len(snap.Features),
						dwellCnt: len(snap.ModuleDwellSec),
						tz:       m.cfg().NormalizedTimeZone(),
						locale:   i18n.Active(),
					}
				}, func(_ hmChartsKey) {
					snap := m.cachedTelemetrySnapshot()

					ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10), s.Radius(p.CardRadius), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_heatmap_rank_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							for _, cat := range []struct {
								id       string
								labelKey string
							}{
								{"all", "t_common_all"},
								{string(telemetry.CategoryNav), "t_heatmap_cat_nav"},
								{string(telemetry.CategoryClick), "t_heatmap_cat_click"},
								{string(telemetry.CategorySwitch), "t_heatmap_cat_switch"},
								{string(telemetry.CategoryLaunch), "t_heatmap_cat_launch"},
								{string(telemetry.CategoryWorkspace), "t_heatmap_cat_workspace"},
								{string(telemetry.CategoryShortcut), "t_heatmap_cat_shortcut"},
							} {
								catID := cat.id
								active := m.heatmapCategory == catID || (m.heatmapCategory == "" && catID == "all")
								uikit.RenderToggleChip(p, "hm-cat-"+catID, i18n.T(cat.labelKey), active, func() {
									m.heatmapCategory = catID
									m.heatmapRev.Bump()
								})
							}
						})

						filtered := make([]telemetry.FeatureHeatStat, 0, len(snap.Features))
						var maxCount int64 = 1
						for _, f := range snap.Features {
							if m.heatmapCategory != "" && m.heatmapCategory != "all" && string(f.Category) != m.heatmapCategory {
								continue
							}
							filtered = append(filtered, f)
							if f.TotalCount > maxCount {
								maxCount = f.TotalCount
							}
						}
						if len(filtered) > 16 {
							filtered = filtered[:16]
						}

						if len(filtered) == 0 {
							ui.Text(i18n.T("t_heatmap_rank_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
						} else {
							for idx, feat := range filtered {
								ratio := float32(feat.TotalCount) / float32(maxCount)
								if ratio < 0.04 {
									ratio = 0.04
								}
								ui.Column().Key(fmt.Sprintf("hm-feat-%d-%s", idx, feat.TargetID)).Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(feat.TargetID).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
										if feat.Module != "" {
											uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, heatmapModuleLabel(feat.Module))
										}
										ui.Textf("%d", feat.TotalCount).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Accent))
									})
									ui.Box().Style(s.Width(s.Fill), s.Height(6), s.Radius(3), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
										ui.Box().Style(s.Width(s.Percent(ratio*100)), s.Height(s.Fill), s.Radius(3), s.Background(p.Accent))
									})
								})
							}
						}
					})

					// 24 小时时段活跃分布 + 模块停留时长分布
					ui.Row().Style(s.Gap(12), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(280), s.Padding(14, 16), s.Gap(10), s.Radius(p.CardRadius), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text(i18n.T("t_heatmap_hourly_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
								ui.Text(m.timeZoneBadge(time.Now())).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
							})
							var maxHour int64 = 1
							for _, h := range snap.HourlyUTC {
								if h > maxHour {
									maxHour = h
								}
							}
							ui.Row().Style(s.Width(s.Fill), s.Height(74), s.Gap(3), s.Align(s.End)).Children(func() {
								for hr := 0; hr < 24; hr++ {
									cnt := snap.HourlyUTC[hr]
									hPct := float32(cnt) / float32(maxHour)
									barH := max(float32(4), hPct*56)
									col := p.Accent.Alpha(0.25 + 0.75*hPct)
									if cnt == 0 {
										col = p.SurfaceSub
									}
									ui.Column().Key(fmt.Sprintf("hm-hr-%d", hr)).Style(s.Grow(1), s.Align(s.Center), s.Gap(2)).Children(func() {
										ui.Box().Style(s.Width(s.Fill), s.Height(barH), s.Radius(3), s.Background(col))
										if hr%4 == 0 {
											ui.Textf("%02d", hr).Style(s.FontSize(p.FS(9)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
										}
									})
								}
							})
						})

						ui.Column().Style(s.Grow(1), s.MinWidth(280), s.Padding(14, 16), s.Gap(8), s.Radius(p.CardRadius), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Text(i18n.T("t_heatmap_dwell_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							dwellItems := sortedModuleDwell(snap.ModuleDwellSec)
							if len(dwellItems) == 0 {
								ui.Text(i18n.T("t_heatmap_dwell_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
							} else {
								maxSec := dwellItems[0].Sec
								if maxSec <= 0 {
									maxSec = 1
								}
								if len(dwellItems) > 8 {
									dwellItems = dwellItems[:8]
								}
								for _, di := range dwellItems {
									pct := float32(di.Sec) / float32(maxSec) * 100
									if pct < 5 {
										pct = 5
									}
									ui.Column().Key("hm-dw-"+di.Module).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
										ui.Row().Style(s.Align(s.Center)).Children(func() {
											ui.Text(heatmapModuleLabel(di.Module)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
											ui.Text(formatDwellDuration(di.Sec)).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
										})
										ui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(3), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
											ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Radius(3), s.Background(p.Cyan))
										})
									})
								}
							}
						})
					})
				})

				// 可选服务端脱敏上报配置（输入框固定挂载在 DynamicOn 外）
				cfg := m.cfg()
				ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(8), s.Radius(p.CardRadius), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_heatmap_upload_title"), i18n.T("t_heatmap_upload_desc"))
					upEn := cfg.Telemetry.UploadEnabled
					ui.Row().Style(s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_heatmap_toggle_upload")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
						upEnSig := uikit.BindBool(&upEn, func(v bool) {
							m.updateConfig(func(c *appcfg.Config) { c.Telemetry.UploadEnabled = v })
							m.saveConfigAsync()
							m.heatmapRev.Bump()
						})
						ui.Switch(upEnSig, "").Key("hm-up-en").Label(i18n.T("t_heatmap_toggle_upload"))
					})
					upURL := cfg.Telemetry.UploadEndpoint
					renderBoundInputDynamicPassword(p, "hm-up-url", &upURL, i18n.T("t_heatmap_endpoint_placeholder"), i18n.T("t_heatmap_endpoint_aria"), func() bool {
						m.heatmapRev.Track()
						return m.privacyMask() && privacy.IsPrivateEndpoint(m.cfg().Telemetry.UploadEndpoint)
					}, func(val string) {
						m.updateConfig(func(c *appcfg.Config) { c.Telemetry.UploadEndpoint = val })
						m.saveConfigAsync()
					})
					ui.DynamicOn(func() struct {
						uploading   bool
						errMsg      string
						okMsg       string
						privacyMask bool
						locale      string
					} {
						m.heatmapRev.Track()
						return struct {
							uploading   bool
							errMsg      string
							okMsg       string
							privacyMask bool
							locale      string
						}{m.telemetryUploading, m.telemetryLastUploadErr, m.telemetryLastUploadMsg, m.privacyMask(), i18n.Active()}
					}, func(_ struct {
						uploading   bool
						errMsg      string
						okMsg       string
						privacyMask bool
						locale      string
					}) {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
							lbl := i18n.T("t_heatmap_btn_upload_now")
							if m.telemetryUploading {
								lbl = i18n.T("t_heatmap_btn_uploading")
							}
							uikit.RenderPillButton(p, "hm-up-now", uikit.IconRefresh, lbl, false, func() {
								if !m.telemetryUploading {
									m.uploadTelemetryAsync(true)
									m.heatmapRev.Bump()
								}
							})
							if m.telemetryLastUploadErr != "" {
								ui.Text(m.maskFreeText(m.telemetryLastUploadErr)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
							} else if m.telemetryLastUploadMsg != "" {
								ui.Text(m.maskFreeText(m.telemetryLastUploadMsg)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Success))
							}
						})
					})
				})
			})
		})
	})
}

// renderRoleOnboardingModal 渲染角色画像引导弹窗（支持 4 类典型角色快速切换）
func (m *Controller) renderRoleOnboardingModal(p uikit.Palette) {
	c := ui.Current()
	winSize := c.Size()
	modalWidthAttr := s.Dynamic(func() s.Attr {
		winW := winSize.Get().Width
		modalW := float32(620)
		if winW > 0 && winW-32 < modalW {
			modalW = max(360, winW-32)
		}
		return s.Of(s.Width(modalW), s.MaxWidth(modalW))
	})

	ui.Show(func() bool {
		m.modalRev.Track()
		return !m.shutDown && m.roleOnboardingOpen
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock(overlayRoleOnboarding, uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					m.roleOnboardingOpen = false
					m.modalRev.Bump()
				}),
			})
			back := ui.Box().Key("role-onb-backdrop").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(52), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 52)

			ui.Column().Key("role-onb-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(53), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("role-onb-card").Selectable().Style(modalWidthAttr, s.Padding(18, 20), s.Gap(14)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_onboarding_title"))
				uikit.StyleFloatingPanel(card, p, 14, false)
				mask.BindPanel(card)

				card.Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Box().Style(uikit.SizeAttr(30, 30), s.Radius(8), s.Background(p.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent))
						})
						ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
							ui.Text(i18n.T("t_onboarding_title")).Style(s.FontSize(p.FS(15)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							ui.Text(i18n.T("t_onboarding_subtitle")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
						})
						uikit.RenderIconButton(p, "role-onb-close", uikit.IconClose, i18n.T("t_common_close_esc"), false, func() {
							m.roleOnboardingOpen = false
							m.modalRev.Bump()
						})
					})

					ui.DynamicOn(func() struct {
						role   string
						locale string
					} {
						m.modalRev.Track()
						m.heatmapRev.Track()
						return struct {
							role   string
							locale string
						}{m.cfg().NormalizedUserRole(), i18n.Active()}
					}, func(rk struct {
						role   string
						locale string
					}) {
						curRole := rk.role
						ui.Row().Style(s.Gap(10), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
							for _, rd := range allUserRoles {
								rdCopy := rd
								active := curRole == rdCopy.ID
								var stateAttr s.Attr
								if active {
									stateAttr = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1.5), s.BorderColor(p.Accent))
								} else {
									stateAttr = s.Of(s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Border), s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong)))
								}
								optBtn := ui.ButtonBase().Key("role-opt-"+rdCopy.ID).Style(s.Grow(1), s.MinWidth(240), s.Padding(12, 13), s.Radius(10), s.Justify(s.Start), s.Align(s.Start), s.Cursor(s.CursorPointer), stateAttr).Label(i18n.T(rdCopy.TitleKey))
								optBtn.Children(func() {
									ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
											icCol := p.TextMuted
											fg := p.Text
											if active {
												icCol, fg = p.Accent, p.Accent
											}
											ui.Icon(rdCopy.Icon).Style(uikit.SizeAttr(15, 15), s.TextColor(icCol), s.NoShrink(true))
											ui.Text(i18n.T(rdCopy.TitleKey)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.Grow(1), s.SingleLine(true))
											if active {
												uikit.RenderTinyTag(p, p.Card, p.Accent, i18n.T("t_heatmap_role_current_badge"))
											}
										})
										ui.Text(i18n.T(rdCopy.DescKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
										if rdCopy.TagKey != "" {
											ui.Text(i18n.T(rdCopy.TagKey)).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
										}
									})
								})
								optBtn.OnClick(uikit.Action(func() {
									m.applyUserRole(rdCopy.ID, true)
								}))
							}
						})
					})

					ui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
						uikit.RenderPillButton(p, "role-onb-skip", nil, i18n.T("t_common_close"), false, func() {
							m.roleOnboardingOpen = false
							m.modalRev.Bump()
						})
					})
				})
			})
		})
	})
}
