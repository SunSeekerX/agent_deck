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
func (m *Controller) renderHeatmapModule(c *ui.Context, p uikit.Palette) {
	if m.telemetry == nil {
		m.initTelemetry()
	}
	cfg := m.cfg()
	snap := telemetry.Snapshot{}
	if m.telemetry != nil {
		snap = m.telemetry.Snapshot()
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().FillWidth().Padding(16, 20, 26, 20).Gap(14).Children(func() {
			// 顶部标题、采集开关与操作按钮
			ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, i18n.T("t_heatmap_header_title")).FontSize(p.FS(17)).FontWeight(p.FW(700)).TextColor(p.Text)
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T(roleTitleKeyFor(cfg.NormalizedUserRole())))
					})
					ui.Text(c, i18n.T("t_heatmap_header_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				})
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					en := cfg.Telemetry.Enabled
					ui.Row(c).Gap(5).AlignItems(ui.Center).Padding(4, 9).Radius(99).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Text(c, i18n.T("t_heatmap_toggle_collect")).FontSize(p.FS(11.5)).TextColor(p.Text)
						if ui.Switch(c.Key("hm-enable"), &en).Label(i18n.T("t_heatmap_toggle_collect")).Changed() {
							m.updateConfig(func(c *appcfg.Config) { c.Telemetry.Enabled = en })
							if m.telemetry != nil {
								m.telemetry.SetEnabled(en)
							}
							m.saveConfigAsync()
						}
					})
					if uikit.RenderPillButton(c, p, "hm-role-switch", uikit.IconSparkle, i18n.T("t_heatmap_feat_role_select"), false) {
						m.OpenRoleOnboarding()
					}
					if uikit.RenderPillButton(c, p, "hm-export", uikit.IconDownload, i18n.T("t_heatmap_btn_export"), false) {
						m.exportTelemetryJSONAsync()
					}
					if uikit.RenderDangerAction(c, p, "hm-clear", uikit.IconTrash, i18n.T("t_heatmap_btn_clear")) {
						if m.host != nil {
							m.host.Confirm(host.ConfirmSpec{
								Title:        i18n.T("t_heatmap_clear_title"),
								Message:      i18n.T("t_heatmap_clear_msg"),
								ConfirmLabel: i18n.T("t_heatmap_btn_clear"),
								Danger:       true,
								OnConfirm: func() {
									if m.telemetry != nil {
										_ = m.telemetry.Clear()
									}
									m.pushToast(i18n.T("t_heatmap_toast_cleared"), "", "success")
								},
							})
						} else if m.telemetry != nil {
							_ = m.telemetry.Clear()
						}
					}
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
			ui.Row(c).Gap(8).Wrap().Children(func() {
				uikit.RenderMetricTile(c, p, i18n.T("t_heatmap_kpi_total"), fmt.Sprintf("%d", snap.TotalEvents),
					fmt.Sprintf("%s: %d", i18n.T("t_heatmap_kpi_today"), snap.TodayEvents), p.Accent)
				uikit.RenderMetricTile(c, p, i18n.T("t_heatmap_kpi_features"), fmt.Sprintf("%d", len(snap.Features)),
					i18n.T("t_heatmap_rank_hint"), p.Cyan)
				uikit.RenderMetricTile(c, p, i18n.T("t_heatmap_dwell_title"), formatDwellDuration(totalDwell),
					dwellSub, p.Success)
				uikit.RenderMetricTile(c, p, i18n.T("t_heatmap_kpi_pending"), fmt.Sprintf("%d", snap.PendingQueueLen),
					firstNonEmpty(m.telemetryLastUploadMsg, i18n.T("t_heatmap_local_only")), p.Text)
			})

			// 分类筛选与功能热度排行
			ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(p.CardRadius).Background(p.Card).Border(1, p.Border).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_heatmap_rank_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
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
						active := m.heatmapCategory == cat.id || (m.heatmapCategory == "" && cat.id == "all")
						if uikit.RenderToggleChip(c, p, "hm-cat-"+cat.id, i18n.T(cat.labelKey), active) {
							m.heatmapCategory = cat.id
						}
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
					ui.Text(c, i18n.T("t_heatmap_rank_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				} else {
					for idx, feat := range filtered {
						ratio := float32(feat.TotalCount) / float32(maxCount)
						if ratio < 0.04 {
							ratio = 0.04
						}
						ui.Column(c.Key(fmt.Sprintf("hm-feat-%d-%s", idx, feat.TargetID))).FillWidth().Gap(3).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, feat.TargetID).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
								if feat.Module != "" {
									uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, heatmapModuleLabel(feat.Module))
								}
								ui.Text(c, fmt.Sprintf("%d", feat.TotalCount)).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Accent)
							})
							ui.Box(c).FillWidth().Height(6).Radius(3).Background(p.SurfaceSub).Clip().Children(func() {
								ui.Box(c).WidthPercent(ratio * 100).FillHeight().Radius(3).Background(p.Accent)
							})
						})
					}
				}
			})

			// 24 小时时段活跃分布 + 模块停留时长分布
			ui.Row(c).Gap(12).Wrap().AlignItems(ui.Stretch).Children(func() {
				// 24h 活跃网格
				ui.Column(c).Grow(1).MinWidth(280).Padding(14, 16).Gap(10).Radius(p.CardRadius).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, i18n.T("t_heatmap_hourly_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						ui.Text(c, m.timeZoneBadge(time.Now())).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
					})
					var maxHour int64 = 1
					for _, h := range snap.HourlyUTC {
						if h > maxHour {
							maxHour = h
						}
					}
					ui.Row(c).FillWidth().Height(74).Gap(3).AlignItems(ui.End).Children(func() {
						for hr := 0; hr < 24; hr++ {
							cnt := snap.HourlyUTC[hr]
							hPct := float32(cnt) / float32(maxHour)
							barH := max(float32(4), hPct*56)
							col := p.Accent.Alpha(0.25 + 0.75*hPct)
							if cnt == 0 {
								col = p.SurfaceSub
							}
							ui.Column(c.Key(fmt.Sprintf("hm-hr-%d", hr))).Grow(1).AlignItems(ui.Center).Gap(2).Children(func() {
								ui.Box(c).FillWidth().Height(barH).Radius(3).Background(col)
								if hr%4 == 0 {
									ui.Text(c, fmt.Sprintf("%02d", hr)).FontSize(p.FS(9)).FontFeatures("tnum").TextColor(p.TextMuted)
								}
							})
						}
					})
				})

				// 模块停留时长
				ui.Column(c).Grow(1).MinWidth(280).Padding(14, 16).Gap(8).Radius(p.CardRadius).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Text(c, i18n.T("t_heatmap_dwell_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
					dwellItems := sortedModuleDwell(snap.ModuleDwellSec)
					if len(dwellItems) == 0 {
						ui.Text(c, i18n.T("t_heatmap_dwell_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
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
							ui.Column(c.Key("hm-dw-"+di.Module)).FillWidth().Gap(2).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Children(func() {
									ui.Text(c, heatmapModuleLabel(di.Module)).FontSize(p.FS(11.5)).TextColor(p.Text).Grow(1).SingleLine()
									ui.Text(c, formatDwellDuration(di.Sec)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary)
								})
								ui.Box(c).FillWidth().Height(5).Radius(3).Background(p.SurfaceSub).Clip().Children(func() {
									ui.Box(c).WidthPercent(pct).FillHeight().Radius(3).Background(p.Cyan)
								})
							})
						}
					}
				})
			})

			// 可选服务端脱敏上报配置
			ui.Column(c).FillWidth().Padding(14, 16).Gap(8).Radius(p.CardRadius).Background(p.Card).Border(1, p.Border).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_heatmap_upload_title"), i18n.T("t_heatmap_upload_desc"))
				upEn := cfg.Telemetry.UploadEnabled
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_heatmap_toggle_upload")).FontSize(p.FS(12)).TextColor(p.Text).Grow(1)
					if ui.Switch(c.Key("hm-up-en"), &upEn).Label(i18n.T("t_heatmap_toggle_upload")).Changed() {
						m.updateConfig(func(c *appcfg.Config) { c.Telemetry.UploadEnabled = upEn })
						m.saveConfigAsync()
					}
				})
				upURL := cfg.Telemetry.UploadEndpoint
				uikit.RenderStyledInput(c, p, "hm-up-url", &upURL, i18n.T("t_heatmap_endpoint_placeholder"), i18n.T("t_heatmap_endpoint_aria"), false)
				if upURL != cfg.Telemetry.UploadEndpoint {
					val := upURL
					m.updateConfig(func(c *appcfg.Config) { c.Telemetry.UploadEndpoint = val })
					m.saveConfigAsync()
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					lbl := i18n.T("t_heatmap_btn_upload_now")
					if m.telemetryUploading {
						lbl = i18n.T("t_heatmap_btn_uploading")
					}
					if uikit.RenderPillButton(c, p, "hm-up-now", uikit.IconRefresh, lbl, false) && !m.telemetryUploading {
						m.uploadTelemetryAsync(true)
					}
					if m.telemetryLastUploadErr != "" {
						ui.Text(c, m.telemetryLastUploadErr).FontSize(p.FS(11)).TextColor(p.Danger)
					} else if m.telemetryLastUploadMsg != "" {
						ui.Text(c, m.telemetryLastUploadMsg).FontSize(p.FS(11)).TextColor(p.Success)
					}
				})
			})
		})
	})
}

// renderRoleOnboardingModal 渲染角色画像引导弹窗（支持 4 类典型角色快速切换）
func (m *Controller) renderRoleOnboardingModal(c *ui.Context, p uikit.Palette) {
	if !m.roleOnboardingOpen {
		return
	}
	curRole := m.cfg().NormalizedUserRole()
	winW, _ := c.Size()
	modalW := float32(620)
	if winW > 0 && winW-32 < modalW {
		modalW = max(360, winW-32)
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("role-onb-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(52).Children(func() {
			back := ui.Box(c.Key("role-onb-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.roleOnboardingOpen = false
			}

			card := ui.Column(c.Key("role-onb-card")).Width(modalW).MaxWidth(modalW).Padding(18, 20).Gap(14).
				ZIndex(2).Modal().Role(ui.RoleDialog).Label(i18n.T("t_onboarding_title")).Transition(uikit.ModalMotion)
			uikit.StyleFloatingPanel(card, p, 14, false)

			card.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Box(c).Size(30, 30).Radius(8).Background(p.AccentSoft).Center().Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconSparkle).Size(16, 16).TextColor(p.Accent)
					})
					ui.Column(c).Grow(1).Gap(2).Children(func() {
						ui.Text(c, i18n.T("t_onboarding_title")).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text)
						ui.Text(c, i18n.T("t_onboarding_subtitle")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
					})
					if uikit.RenderIconButton(c, p, "role-onb-close", uikit.IconClose, i18n.T("t_common_close_esc"), false) {
						m.roleOnboardingOpen = false
					}
				})

				ui.Row(c).Gap(10).Wrap().AlignItems(ui.Stretch).Children(func() {
					for _, rd := range allUserRoles {
						rdCopy := rd
						active := curRole == rdCopy.ID
						optBtn := ui.ButtonBase(c.Key("role-opt-"+rdCopy.ID)).Grow(1).MinWidth(240).Padding(12, 13).Radius(10).
							Justify(ui.Start).AlignItems(ui.Start).Cursor(ui.CursorPointer).Label(i18n.T(rdCopy.TitleKey))
						if active {
							optBtn.Background(p.AccentSoft).Border(1.5, p.Accent)
						} else if optBtn.Hovered() {
							optBtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
						} else {
							optBtn.Background(p.Canvas).Border(1, p.Border)
						}
						optBtn.Children(func() {
							ui.Column(c).FillWidth().Gap(5).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
									icCol := p.TextMuted
									fg := p.Text
									if active {
										icCol, fg = p.Accent, p.Accent
									}
									ui.Icon(c, rdCopy.Icon).Size(15, 15).TextColor(icCol).Shrink(0)
									ui.Text(c, i18n.T(rdCopy.TitleKey)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(fg).Grow(1).SingleLine()
									if active {
										uikit.RenderTinyTag(c, p, p.Card, p.Accent, i18n.T("t_heatmap_role_current_badge"))
									}
								})
								ui.Text(c, i18n.T(rdCopy.DescKey)).FontSize(p.FS(11)).TextColor(p.TextSecondary)
								if rdCopy.TagKey != "" {
									ui.Text(c, i18n.T(rdCopy.TagKey)).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
								}
							})
						})
						if optBtn.Clicked() {
							m.applyUserRole(rdCopy.ID, true)
						}
					}
				})

				ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
					if uikit.RenderPillButton(c, p, "role-onb-skip", nil, i18n.T("t_common_close"), false) {
						m.roleOnboardingOpen = false
					}
				})
			})
		})
	})
}
