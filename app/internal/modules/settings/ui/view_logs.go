package ui

import (
	"fmt"
	"sort"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// renderSettingsSectionLogs 渲染「偏好设置 -> 日志与诊断」：
// 1. 运行日志级别热切换、滚动轮转/保留策略、磁盘健康与一键导出脱敏诊断包 (.zip)
// 2. 历史崩溃与异常退出报告（含 Go runtime / Panic / 原生 stderr / 上次异常退出）原地预览与复制
// 3. 进程内实时运行日志流查看器（级别筛选、搜索、暂停跟踪、复制与清空视图）
func (m *Controller) renderSettingsSectionLogs(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color) {
	m.syncLogsWatchState(true)
	m.ensureLogsLoaded()
	cfg := m.cfg()
	lg := cfg.Logging
	lg.Normalize()
	h := m.logs.Health
	liveStats := applog.LiveMemoryStats()

	// 卡片 1：运行日志落盘策略与诊断包导出
	ui.Column(c).Gap(9).Padding(11, 13).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_logs_policy_card_title"), i18n.T("t_logs_policy_card_hint"))

		ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			if liveStats.CrashCaptureOn {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_logs_badge_capture_on"))
			} else {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_logs_badge_capture_off"))
			}
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_logs_badge_disk", i18n.Args{"size": formatByteSize(h.TotalDiskBytes)}))
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_logs_badge_archives", i18n.Args{"count": h.ArchiveCount}))
			weBg, weFg := p.SurfaceSub, p.TextMuted
			if liveStats.ErrorCount > 0 {
				weBg, weFg = p.DangerSoft, p.Danger
			} else if liveStats.WarnCount > 0 {
				weBg, weFg = p.WarningSoft, p.Warning
			}
			uikit.RenderBadge(c, p, weBg, weFg, i18n.Tf("t_logs_badge_warn_err", i18n.Args{"warns": liveStats.WarnCount, "errors": liveStats.ErrorCount}))
		})

		// 日志级别实时热切换
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_logs_level_label")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, lvl := range []struct {
				id  string
				key string
			}{
				{"debug", "t_logs_level_debug"},
				{"info", "t_logs_level_info"},
				{"warn", "t_logs_level_warn"},
				{"error", "t_logs_level_error"},
			} {
				lvlID := lvl.id
				if uikit.RenderToggleChip(c, p, "set-log-lvl-"+lvlID, i18n.T(lvl.key), liveStats.Level.String() == lvlID) {
					m.chooseLoggingLevel(lvlID)
				}
			}
		})

		// 单文件大小上限（MB）与归档份数
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_logs_max_size_label")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, mb := range []int{5, 10, 20, 50} {
				val := mb
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-log-mb-%d", val), fmt.Sprintf("%d MB", val), lg.MaxSizeMB == val) {
					m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.MaxSizeMB = val })
				}
			}
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_logs_max_files_label")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, n := range []int{5, 10, 20, 30} {
				val := n
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-log-files-%d", val), fmt.Sprintf("%d", val), lg.MaxFiles == val) {
					m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.MaxFiles = val })
				}
			}
			ui.Text(c, i18n.T("t_logs_max_age_label")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Padding(0, 0, 0, 8)
			for _, d := range []int{7, 14, 30, 90} {
				val := d
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-log-days-%d", val), i18n.Tf("t_settings_storage_days_unit", i18n.Args{"days": val}), lg.MaxAgeDays == val) {
					m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.MaxAgeDays = val })
				}
			}
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, i18n.T("t_logs_keep_crashes_label")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			for _, k := range []int{10, 30, 50, 100} {
				val := k
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("set-log-keepc-%d", val), fmt.Sprintf("%d", val), lg.KeepCrashReports == val) {
					m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.KeepCrashReports = val })
				}
			}
		})

		compressVal := lg.Compress
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_logs_compress_label")).FontSize(p.FS(11.5)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_logs_compress_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			if ui.Switch(c.Key("set-log-gzip"), &compressVal).Label(i18n.T("t_logs_compress_label")).Changed() {
				val := compressVal
				m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.Compress = val })
			}
		})

		if h.ActiveLogPath != "" {
			ui.Text(c, h.ActiveLogPath).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
		}
		if errText := strings.TrimSpace(liveStats.LastWriteError); errText != "" {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Padding(7, 9).Radius(6).Background(p.DangerSoft).Border(1, p.Danger).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Danger).Shrink(0)
				ui.Text(c, i18n.T("t_logs_init_failed_title")+": "+errText).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Danger).Grow(1)
			})
		}

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			expLbl := i18n.T("t_logs_btn_export_bundle")
			if m.logs.ExportBusy {
				expLbl = i18n.T("t_logs_btn_exporting")
			}
			if uikit.RenderPrimaryAction(c, p, "set-log-export", uikit.IconDownload, expLbl) && !m.logs.ExportBusy {
				m.exportDiagnosticBundleAsync()
			}
			if uikit.RenderPillButton(c, p, "set-log-open-dir", uikit.IconFolder, i18n.T("t_logs_btn_open_dir"), false) {
				m.openAppLogsFolder()
			}
			if uikit.RenderPillButton(c, p, "set-log-open-active", uikit.IconFile, i18n.T("t_logs_btn_open_active"), false) {
				m.openActiveLogFileInExplorer()
			}
			if uikit.RenderPillButton(c, p, "set-log-clear-arch", uikit.IconTrash, i18n.T("t_logs_btn_clear_archives"), false) {
				m.clearOldLogArchivesAsync()
			}
			if uikit.RenderPillButton(c, p, "set-log-refresh", uikit.IconRefresh, i18n.T("t_logs_btn_refresh"), false) {
				m.refreshLogsAndCrashesAsync()
			}
		})

		if m.logs.ExportLastDesc != "" {
			ui.Text(c, m.logs.ExportLastDesc).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Success)
		}
		if m.logs.ExportErr != "" {
			ui.Text(c, m.logs.ExportErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
		}
	})

	// 卡片 2：崩溃与异常退出报告
	ui.Column(c).Gap(8).Padding(11, 13).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(crashHeaderColor(p, len(m.logs.Crashes))).Shrink(0)
			ui.Text(c, i18n.T("t_logs_crashes_card_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			cntBg, cntFg := p.SuccessSoft, p.Success
			if len(m.logs.Crashes) > 0 {
				cntBg, cntFg = p.DangerSoft, p.Danger
			}
			uikit.RenderBadge(c, p, cntBg, cntFg, fmt.Sprintf("%d", len(m.logs.Crashes)))
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "set-crash-ref", uikit.IconRefresh, i18n.T("t_logs_btn_refresh"), false) {
				m.refreshLogsAndCrashesAsync()
			}
			if len(m.logs.Crashes) > 0 {
				if uikit.RenderDangerAction(c, p, "set-crash-clr", uikit.IconTrash, i18n.T("t_logs_crashes_btn_clear_all")) {
					m.requestClearAllCrashReports()
				}
			}
		})
		ui.Text(c, i18n.T("t_logs_crashes_card_hint")).FontSize(p.FS(11)).TextColor(p.TextSecondary)

		if m.logs.CrashesLoading && len(m.logs.Crashes) == 0 {
			ui.Text(c, i18n.T("t_logs_crashes_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		} else if len(m.logs.Crashes) == 0 {
			ui.Row(c).Padding(9, 11).Radius(8).Gap(7).AlignItems(ui.Center).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(p.Success).Shrink(0)
				ui.Text(c, i18n.T("t_logs_crashes_empty")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
		} else {
			ui.Scroll(c).MaxHeight(200).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					for idx, rep := range m.logs.Crashes {
						repCopy := rep
						selected := m.logs.SelectedCrashFile == repCopy.FileName
						row := ui.ButtonBase(c.Key(fmt.Sprintf("crash-row-%d-%s", idx, repCopy.FileName))).
							FillWidth().Padding(8, 10).Radius(8).Justify(ui.Start).AlignItems(ui.Center).Gap(8).
							Cursor(ui.CursorPointer).Label(repCopy.FileName)
						if selected {
							row.Background(p.AccentSoft).Border(1, p.AccentBorder)
						} else if row.Hovered() {
							row.Background(p.CardHover).Border(1, p.BorderStrong)
						} else {
							row.Background(p.SurfaceSub).Border(1, p.Border)
						}
						row.Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									kBg, kFg := crashKindBadgeColors(p, repCopy.Kind)
									uikit.RenderTinyTag(c, p, kBg, kFg, i18n.T(crashKindLabelKey(repCopy.Kind)))
									ui.Text(c, m.formatDateTimeWithTZ(repCopy.OccurredAt)).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Text).SingleLine()
									if repCopy.Component != "" {
										uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, repCopy.Component)
									}
									uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, formatByteSize(repCopy.SizeBytes))
								})
								summary := firstNonEmpty(repCopy.Summary, repCopy.FileName)
								ui.Text(c, summary).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
							})
						})
						if row.Clicked() {
							m.selectCrashReportAsync(repCopy)
						}
					}
				})
			})

			if m.logs.SelectedCrashFile != "" {
				ui.Column(c).FillWidth().Padding(10, 11).Gap(7).Radius(8).Background(p.Canvas).Border(1, p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, m.logs.SelectedCrashFile).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderPillButton(c, p, "crash-copy-sel", uikit.IconCopy, i18n.T("t_logs_crashes_btn_copy"), false) {
							m.copySelectedCrashReport()
						}
						if uikit.RenderPillButton(c, p, "crash-reveal-sel", uikit.IconFolder, i18n.T("t_logs_crashes_btn_reveal"), false) {
							m.openCrashFileInExplorer(m.logs.SelectedCrashPath)
						}
						if uikit.RenderDangerAction(c, p, "crash-del-sel", uikit.IconTrash, i18n.T("t_logs_crashes_btn_delete")) {
							m.deleteCrashReportAsync(m.logs.SelectedCrashFile)
						}
					})
					if m.logs.SelectedCrashTruncated {
						ui.Text(c, i18n.T("t_logs_crashes_truncated_note")).FontSize(p.FS(10.5)).TextColor(p.Warning)
					}
					if m.logs.SelectedCrashLoading {
						ui.Text(c, i18n.T("t_logs_crashes_loading")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					} else if m.logs.SelectedCrashErr != "" {
						ui.Text(c, m.logs.SelectedCrashErr).FontSize(p.FS(11)).TextColor(p.Danger)
					} else {
						ui.Scroll(c).MaxHeight(260).FillWidth().Children(func() {
							ui.Text(c, m.logs.SelectedCrashContent).Selectable().FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextSecondary)
						})
					}
				})
			}
		}
	})

	// 卡片 3：实时运行日志浏览器（内存环形缓冲，零磁盘阻塞）
	entries := m.filteredLiveLogs()
	ui.Column(c).Gap(8).Padding(11, 13).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_logs_live_card_title"), i18n.Tf("t_logs_live_card_hint", i18n.Args{
			"shown": len(entries),
			"total": liveStats.BufferedEntries,
		}))

		ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			for _, lf := range []struct {
				id  string
				key string
			}{
				{"all", "t_logs_level_all"},
				{"debug", "t_logs_level_debug"},
				{"info", "t_logs_level_info"},
				{"warn", "t_logs_level_warn"},
				{"error", "t_logs_level_error"},
			} {
				id := lf.id
				if uikit.RenderToggleChip(c, p, "live-log-lvl-"+id, i18n.T(lf.key), m.logs.LevelFilter == id) {
					m.logs.LevelFilter = id
				}
			}
			ui.Column(c).Grow(1).MinWidth(150).Children(func() {
				uikit.RenderStyledInput(c, p, "live-log-search", &m.logs.SearchQuery, i18n.T("t_logs_live_search_placeholder"), i18n.T("t_logs_live_search_a11y"), false)
			})
			pauseIcon, pauseKey := uikit.IconStop, "t_logs_live_btn_pause"
			if m.logs.Paused {
				pauseIcon, pauseKey = uikit.IconPlay, "t_logs_live_btn_resume"
			}
			if uikit.RenderPillButton(c, p, "live-log-pause", pauseIcon, i18n.T(pauseKey), m.logs.Paused) {
				m.toggleLiveLogPause()
			}
			if uikit.RenderPillButton(c, p, "live-log-copy", uikit.IconCopy, i18n.T("t_logs_live_btn_copy"), false) {
				m.copyFilteredLogs()
			}
			if uikit.RenderPillButton(c, p, "live-log-clear", uikit.IconTrash, i18n.T("t_logs_live_btn_clear_view"), false) {
				applog.ClearRing()
				m.logs.PausedSnapshot = nil
			}
		})

		if len(entries) == 0 {
			ui.Text(c, i18n.T("t_logs_live_empty")).Padding(12, 4).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		} else {
			loc := cfg.EffectiveLocation()
			ui.Scroll(c).MaxHeight(340).FillWidth().Padding(8, 10).Radius(8).Background(p.Canvas).Border(1, p.Border).Children(func() {
				ui.Column(c).FillWidth().Gap(4).Direction(ui.LeftToRight).Children(func() {
					for _, e := range entries {
						lBg, lFg := logLevelColors(p, e.Level)
						tsStr := e.Time.In(loc).Format("15:04:05.000")
						attrStr := formatCompactLogAttrs(e.Attrs)
						ui.Row(c.Key(fmt.Sprintf("log-ent-%d", e.Seq))).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
							ui.Text(c, tsStr).FontSize(p.FS(10.5)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0).SingleLine()
							uikit.RenderTinyTag(c, p, lBg, lFg, strings.ToUpper(e.Level.String()))
							if e.Component != "" {
								uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, e.Component)
							}
							line := e.Message
							if attrStr != "" {
								line += "  " + attrStr
							}
							ui.Text(c, line).Selectable().FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Text).Grow(1).MinWidth(0)
						})
					}
				})
			})
		}
	})
}

func crashHeaderColor(p uikit.Palette, count int) ui.Color {
	if count > 0 {
		return p.Danger
	}
	return p.Success
}

func crashKindLabelKey(kind applog.CrashKind) string {
	switch kind {
	case applog.CrashKindRuntime:
		return "t_logs_crash_kind_runtime"
	case applog.CrashKindNativeStderr:
		return "t_logs_crash_kind_native_stderr"
	case applog.CrashKindUncleanExit:
		return "t_logs_crash_kind_unclean_exit"
	case applog.CrashKindFatalError:
		return "t_logs_crash_kind_fatal"
	default:
		return "t_logs_crash_kind_panic"
	}
}

func crashKindBadgeColors(p uikit.Palette, kind applog.CrashKind) (ui.Color, ui.Color) {
	switch kind {
	case applog.CrashKindRuntime, applog.CrashKindFatalError:
		return p.DangerSoft, p.Danger
	case applog.CrashKindUncleanExit, applog.CrashKindNativeStderr:
		return p.WarningSoft, p.Warning
	default:
		return p.AccentSoft, p.Accent
	}
}

func logLevelColors(p uikit.Palette, lvl applog.Level) (ui.Color, ui.Color) {
	switch lvl {
	case applog.LevelError:
		return p.DangerSoft, p.Danger
	case applog.LevelWarn:
		return p.WarningSoft, p.Warning
	case applog.LevelDebug:
		return p.SurfaceSub, p.TextMuted
	default:
		return p.CyanSoft, p.Cyan
	}
}

func formatCompactLogAttrs(attrs map[string]string) string {
	if len(attrs) == 0 {
		return ""
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(k)
		b.WriteByte('=')
		v := attrs[k]
		if len(v) > 160 {
			v = v[:157] + "..."
		}
		b.WriteString(v)
	}
	return b.String()
}
