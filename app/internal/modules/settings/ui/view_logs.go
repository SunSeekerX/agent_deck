package ui

import (
	"fmt"
	"sort"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSettingsSectionLogs 渲染「偏好设置 -> 日志与诊断」：
// 1. 运行日志级别热切换、滚动轮转/保留策略、磁盘健康与一键导出脱敏诊断包 (.zip)
// 2. 历史崩溃与异常退出报告（含 Go runtime / Panic / 原生 stderr / 上次异常退出）原地预览与复制
// 3. 进程内实时运行日志流查看器（级别筛选、搜索、暂停跟踪、复制与清空视图）
func (m *Controller) renderSettingsSectionLogs(p uikit.Palette, secRad float32, secBg s.Color) {
	m.syncLogsWatchState(true)
	m.ensureLogsLoaded()

	// 卡片 1：运行日志落盘策略与诊断包导出
	type logPolicyKey struct {
		level        string
		maxSizeMB    int
		maxFiles     int
		maxAgeDays   int
		keepCrashes  int
		compress     bool
		diskBytes    int64
		archives     int
		warns        uint64
		errors       uint64
		captureOn    bool
		activePath   string
		lastWriteErr string
		exportBusy   bool
		exportDesc   string
		exportErr    string
		privacyMask  bool
		locale       string
	}
	ui.DynamicOn(func() logPolicyKey {
		m.logsRev.Track()
		lg := m.cfg().Logging
		lg.Normalize()
		h := m.logs.Health
		ls := applog.LiveMemoryStats()
		return logPolicyKey{
			level:        ls.Level.String(),
			maxSizeMB:    lg.MaxSizeMB,
			maxFiles:     lg.MaxFiles,
			maxAgeDays:   lg.MaxAgeDays,
			keepCrashes:  lg.KeepCrashReports,
			compress:     lg.Compress,
			diskBytes:    h.TotalDiskBytes,
			archives:     h.ArchiveCount,
			warns:        ls.WarnCount,
			errors:       ls.ErrorCount,
			captureOn:    ls.CrashCaptureOn,
			activePath:   h.ActiveLogPath,
			lastWriteErr: strings.TrimSpace(ls.LastWriteError),
			exportBusy:   m.logs.ExportBusy,
			exportDesc:   m.logs.ExportLastDesc,
			exportErr:    m.logs.ExportErr,
			privacyMask:  m.privacyMask(),
			locale:       i18n.Active(),
		}
	}, func(_ logPolicyKey) {
		cfg := m.cfg()
		lg := cfg.Logging
		lg.Normalize()
		h := m.logs.Health
		liveStats := applog.LiveMemoryStats()

		ui.Column().Style(s.Gap(9), s.Padding(11, 13), s.Radius(secRad), s.Background(secBg), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_logs_policy_card_title"), "")

			ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
				if liveStats.CrashCaptureOn {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_logs_badge_capture_on"))
				} else {
					uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_logs_badge_capture_off"))
				}
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_logs_badge_disk", i18n.Args{"size": formatByteSize(h.TotalDiskBytes)}))
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_logs_badge_archives", i18n.Args{"count": h.ArchiveCount}))
				weBg, weFg := p.SurfaceSub, p.TextMuted
				if liveStats.ErrorCount > 0 {
					weBg, weFg = p.DangerSoft, p.Danger
				} else if liveStats.WarnCount > 0 {
					weBg, weFg = p.WarningSoft, p.Warning
				}
				uikit.RenderBadge(p, weBg, weFg, i18n.Tf("t_logs_badge_warn_err", i18n.Args{"warns": liveStats.WarnCount, "errors": liveStats.ErrorCount}))
			})

			// 日志级别实时热切换
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_logs_level_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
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
					uikit.RenderToggleChip(p, "set-log-lvl-"+lvlID, i18n.T(lvl.key), liveStats.Level.String() == lvlID, func() {
						m.chooseLoggingLevel(lvlID)
					})
				}
			})

			// 单文件大小上限（MB）与归档份数
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_logs_max_size_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				for _, mb := range []int{5, 10, 20, 50} {
					val := mb
					uikit.RenderToggleChip(p, fmt.Sprintf("set-log-mb-%d", val), fmt.Sprintf("%d MB", val), lg.MaxSizeMB == val, func() {
						m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.MaxSizeMB = val })
					})
				}
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_logs_max_files_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				for _, n := range []int{5, 10, 20, 30} {
					val := n
					uikit.RenderToggleChip(p, fmt.Sprintf("set-log-files-%d", val), fmt.Sprintf("%d", val), lg.MaxFiles == val, func() {
						m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.MaxFiles = val })
					})
				}

				ui.Text(i18n.T("t_logs_max_age_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Padding(0, 0, 0, 8))
				for _, d := range []int{7, 14, 30, 90} {
					val := d
					uikit.RenderToggleChip(p, fmt.Sprintf("set-log-days-%d", val), i18n.Tf("t_settings_storage_days_unit", i18n.Args{"days": val}), lg.MaxAgeDays == val, func() {
						m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.MaxAgeDays = val })
					})
				}
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_logs_keep_crashes_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				for _, k := range []int{10, 30, 50, 100} {
					val := k
					uikit.RenderToggleChip(p, fmt.Sprintf("set-log-keepc-%d", val), fmt.Sprintf("%d", val), lg.KeepCrashReports == val, func() {
						m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.KeepCrashReports = val })
					})
				}
			})

			compressVal := lg.Compress
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Gap(1)).Children(func() {
					ui.Text(i18n.T("t_logs_compress_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
					ui.Text(i18n.T("t_logs_compress_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
				})
				compressSig := uikit.BindBool(&compressVal, func(val bool) {
					m.updateLoggingConfig(func(l *appcfg.LoggingConfig) { l.Compress = val })
				})
				ui.Switch(compressSig, "").Key("set-log-gzip").Label(i18n.T("t_logs_compress_label"))
			})

			if h.ActiveLogPath != "" {
				ui.Text(m.maskPath(h.ActiveLogPath)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
			if errText := strings.TrimSpace(liveStats.LastWriteError); errText != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(7, 9), s.Radius(6), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(i18n.T("t_logs_init_failed_title")+": "+m.maskFreeText(errText)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Danger), s.Grow(1)).Direction(ui.LeftToRight)
				})
			}

			ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				expLbl := i18n.T("t_logs_btn_export_bundle")
				if m.logs.ExportBusy {
					expLbl = i18n.T("t_logs_btn_exporting")
				}
				uikit.RenderPrimaryAction(p, "set-log-export", uikit.IconDownload, expLbl, func() {
					if !m.logs.ExportBusy {
						m.exportDiagnosticBundleAsync()
						m.logsRev.Bump()
					}
				})

				uikit.RenderPillButton(p, "set-log-open-dir", uikit.IconFolder, i18n.T("t_logs_btn_open_dir"), false, func() {
					m.openAppLogsFolder()
					uikit.MarkScopedUpdate()
				})

				uikit.RenderPillButton(p, "set-log-open-active", uikit.IconFile, i18n.T("t_logs_btn_open_active"), false, func() {
					m.openActiveLogFileInExplorer()
					uikit.MarkScopedUpdate()
				})

				uikit.RenderPillButton(p, "set-log-clear-arch", uikit.IconTrash, i18n.T("t_logs_btn_clear_archives"), false, func() {
					m.clearOldLogArchivesAsync()
					uikit.MarkScopedUpdate()
				})

				uikit.RenderPillButton(p, "set-log-refresh", uikit.IconRefresh, i18n.T("t_logs_btn_refresh"), false, func() {
					m.refreshLogsAndCrashesAsync()
					m.logsRev.Bump()
				})
			})

			if m.logs.ExportLastDesc != "" {
				ui.Text(m.maskPath(m.logs.ExportLastDesc)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Success)).Direction(ui.LeftToRight)
			}

			if m.logs.ExportErr != "" {
				ui.Text(m.maskFreeText(m.logs.ExportErr)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger))
			}
		})
	})

	// 卡片 2：崩溃与异常退出报告（ScrollView 固定挂载在 DynamicOn 外部，点击切换选中不滚回顶部）
	type crashListKey struct {
		count       int
		firstFile   string
		lastFile    string
		privacyMask bool
		locale      string
	}
	ui.Column().Style(s.Gap(8), s.Padding(11, 13), s.Radius(secRad), s.Background(secBg), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.DynamicOn(func() struct {
			count  int
			locale string
		} {
			m.logsRev.Track()
			return struct {
				count  int
				locale string
			}{len(m.logs.Crashes), i18n.Active()}
		}, func(_ struct {
			count  int
			locale string
		}) {
			ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(crashHeaderColor(p, len(m.logs.Crashes))), s.NoShrink(true))
				ui.Text(i18n.T("t_logs_crashes_card_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				cntBg, cntFg := p.SuccessSoft, p.Success
				if len(m.logs.Crashes) > 0 {
					cntBg, cntFg = p.DangerSoft, p.Danger
				}
				uikit.RenderBadge(p, cntBg, cntFg, fmt.Sprintf("%d", len(m.logs.Crashes)))
				ui.Spacer()
				uikit.RenderPillButton(p, "set-crash-ref", uikit.IconRefresh, i18n.T("t_logs_btn_refresh"), false, func() {
					m.refreshLogsAndCrashesAsync()
					m.logsRev.Bump()
				})
				if len(m.logs.Crashes) > 0 {
					uikit.RenderDangerAction(p, "set-crash-clr", uikit.IconTrash, i18n.T("t_logs_crashes_btn_clear_all"), func() {
						m.requestClearAllCrashReports()
						uikit.MarkScopedUpdate()
					})
				}
			})
		})

		ui.Show(func() bool {
			m.logsRev.Track()
			return len(m.logs.Crashes) == 0
		}, func() {
			ui.DynamicOn(func() struct {
				loading bool
				locale  string
			} {
				m.logsRev.Track()
				return struct {
					loading bool
					locale  string
				}{m.logs.CrashesLoading, i18n.Active()}
			}, func(_ struct {
				loading bool
				locale  string
			}) {
				if m.logs.CrashesLoading {
					ui.Text(i18n.T("t_logs_crashes_loading")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
					return
				}
				ui.Row().Style(s.Padding(9, 11), s.Radius(8), s.Gap(7), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))
					ui.Text(i18n.T("t_logs_crashes_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				})
			})
		})

		ui.Show(func() bool {
			m.logsRev.Track()
			return len(m.logs.Crashes) > 0
		}, func() {
			ui.ScrollView().Key("set-crashes-scroll").Style(s.MaxHeight(200), s.Width(s.Fill)).Children(func() {
				ui.DynamicOn(func() crashListKey {
					m.logsRev.Track()
					n := len(m.logs.Crashes)
					var first, last string
					if n > 0 {
						first = m.logs.Crashes[0].FileName
						last = m.logs.Crashes[n-1].FileName
					}
					return crashListKey{count: n, firstFile: first, lastFile: last, privacyMask: m.privacyMask(), locale: i18n.Active()}
				}, func(_ crashListKey) {
					ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
						for idx, rep := range m.logs.Crashes {
							repCopy := rep
							row := ui.ButtonBase().Key(fmt.Sprintf("crash-row-%d-%s", idx, repCopy.FileName)).
								Style(
									s.Width(s.Fill), s.Padding(8, 10), s.Radius(8),
									s.Justify(s.Start), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
									s.BorderWidth(1),
									s.Background(func() s.Color {
										m.logsRev.Track()
										if m.logs.SelectedCrashFile == repCopy.FileName {
											return p.AccentSoft
										}
										return p.SurfaceSub
									}),
									s.BorderColor(func() s.Color {
										m.logsRev.Track()
										if m.logs.SelectedCrashFile == repCopy.FileName {
											return p.AccentBorder
										}
										return p.Border
									}),
									s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
								).Label(repCopy.FileName)
							row.Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										kBg, kFg := crashKindBadgeColors(p, repCopy.Kind)
										uikit.RenderTinyTag(p, kBg, kFg, i18n.T(crashKindLabelKey(repCopy.Kind)))
										ui.Text(m.formatDateTimeWithTZ(repCopy.OccurredAt)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true))
										if repCopy.Component != "" {
											uikit.RenderTinyTag(p, p.Card, p.TextSecondary, repCopy.Component)
										}
										uikit.RenderTinyTag(p, p.Card, p.TextMuted, formatByteSize(repCopy.SizeBytes))
									})
									summary := m.maskFreeText(firstNonEmpty(repCopy.Summary, repCopy.FileName))
									ui.Text(summary).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
								})
							})
							row.OnClick(uikit.Action(func() {
								m.selectCrashReportAsync(repCopy)
							}))
						}
					})
				})
			})

			ui.Show(func() bool {
				m.logsRev.Track()
				return m.logs.SelectedCrashFile != ""
			}, func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 11), s.Gap(7), s.Radius(8), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(func() string {
							m.logsRev.Track()
							return m.logs.SelectedCrashFile
						}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderPillButton(p, "crash-copy-sel", uikit.IconCopy, i18n.T("t_logs_crashes_btn_copy"), false, func() {
							m.copySelectedCrashReport()
							uikit.MarkScopedUpdate()
						})
						uikit.RenderPillButton(p, "crash-reveal-sel", uikit.IconFolder, i18n.T("t_logs_crashes_btn_reveal"), false, func() {
							m.openCrashFileInExplorer(m.logs.SelectedCrashPath)
							uikit.MarkScopedUpdate()
						})
						uikit.RenderDangerAction(p, "crash-del-sel", uikit.IconTrash, i18n.T("t_logs_crashes_btn_delete"), func() {
							m.deleteCrashReportAsync(m.logs.SelectedCrashFile)
							uikit.MarkScopedUpdate()
						})
					})
					ui.Show(func() bool {
						m.logsRev.Track()
						return m.logs.SelectedCrashTruncated
					}, func() {
						ui.Text(i18n.T("t_logs_crashes_truncated_note")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning))
					})
					ui.Show(func() bool {
						m.logsRev.Track()
						return m.logs.SelectedCrashLoading
					}, func() {
						ui.Text(i18n.T("t_logs_crashes_loading")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
					})
					ui.Show(func() bool {
						m.logsRev.Track()
						return !m.logs.SelectedCrashLoading && m.logs.SelectedCrashErr != ""
					}, func() {
						ui.Text(func() string {
							m.logsRev.Track()
							return m.maskFreeText(m.logs.SelectedCrashErr)
						}).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
					})
					ui.Show(func() bool {
						m.logsRev.Track()
						return !m.logs.SelectedCrashLoading && m.logs.SelectedCrashErr == ""
					}, func() {
						ui.ScrollView().Key("set-crash-content-scroll").Style(s.MaxHeight(260), s.Width(s.Fill)).Children(func() {
							ui.Text(func() string {
								m.logsRev.Track()
								return m.maskConfigText(m.logs.SelectedCrashContent)
							}).Selectable().Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
						})
					})
				})
			})
		})
	})

	// 卡片 3：实时运行日志浏览器（内存环形缓冲，零磁盘阻塞）
	liveTick := m.liveLogTick()

	ui.Column().Style(s.Gap(8), s.Padding(11, 13), s.Radius(secRad), s.Background(secBg), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.DynamicOn(liveTick.Get, func(_ uint64) {
			entries, _ := m.filteredLiveLogsWithLines()
			curStats := applog.LiveMemoryStats()
			uikit.RenderFieldLabel(p, i18n.T("t_logs_live_card_title"), i18n.Tf("t_logs_live_card_hint", i18n.Args{
				"shown": len(entries),
				"total": curStats.BufferedEntries,
			}))
		})

		ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(func() struct {
				filter string
				locale string
			} {
				m.logsRev.Track()
				return struct {
					filter string
					locale string
				}{m.logs.LevelFilter, i18n.Active()}
			}, func(_ struct {
				filter string
				locale string
			}) {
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
					uikit.RenderToggleChip(p, "live-log-lvl-"+id, i18n.T(lf.key), m.logs.LevelFilter == id, func() {
						m.logs.LevelFilter = id
						m.logsRev.Bump()
						m.bumpLiveLogs()
					})
				}
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(150)).Children(func() {
				renderBoundInput(p, "live-log-search", &m.logs.SearchQuery, i18n.T("t_logs_live_search_placeholder"), i18n.T("t_logs_live_search_a11y"), false, func(string) {
					m.bumpLiveLogs()
				})
			})
			ui.DynamicOn(func() struct {
				paused bool
				locale string
			} {
				m.logsRev.Track()
				return struct {
					paused bool
					locale string
				}{m.logs.Paused, i18n.Active()}
			}, func(_ struct {
				paused bool
				locale string
			}) {
				pauseIcon, pauseKey := uikit.IconStop, "t_logs_live_btn_pause"
				if m.logs.Paused {
					pauseIcon, pauseKey = uikit.IconPlay, "t_logs_live_btn_resume"
				}
				uikit.RenderPillButton(p, "live-log-pause", pauseIcon, i18n.T(pauseKey), m.logs.Paused, func() {
					m.toggleLiveLogPause()
				})
			})

			uikit.RenderPillButton(p, "live-log-copy", uikit.IconCopy, i18n.T("t_logs_live_btn_copy"), false, func() {
				m.copyFilteredLogs()
				uikit.MarkScopedUpdate()
			})

			uikit.RenderPillButton(p, "live-log-clear", uikit.IconTrash, i18n.T("t_logs_live_btn_clear_view"), false, func() {
				m.clearLiveLogView()
			})
		})

		ui.DynamicOn(liveTick.Get, func(_ uint64) {
			rows := m.filteredLiveLogRows()
			if len(rows) == 0 {
				ui.Text(i18n.T("t_logs_live_empty")).Style(s.Padding(12, 4), s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				return
			}
			loc := m.cfg().EffectiveLocation()

			ui.Box().Style(s.Width(s.Fill), s.Height(340), s.Radius(8), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
				ui.List(rows, func(row liveLogRow) uint64 { return row.entry.Seq }, func(row liveLogRow, _ ui.ListRow) {
					e := row.entry
					lBg, lFg := logLevelColors(p, e.Level)
					tsStr := e.Time.In(loc).Format("15:04:05.000")
					ui.Row().Key(fmt.Sprintf("log-ent-%d", e.Seq)).Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(6)).Children(func() {
						ui.Text(tsStr).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
						uikit.RenderTinyTag(p, lBg, lFg, strings.ToUpper(e.Level.String()))
						if e.Component != "" {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, e.Component)
						}
						ui.Text(row.line).Selectable().Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0))
					})
				}).Key("live-logs-list").
					Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8, 10), s.Gap(4))
			})
		})
	})
}

func crashHeaderColor(p uikit.Palette, count int) s.Color {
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

func crashKindBadgeColors(p uikit.Palette, kind applog.CrashKind) (s.Color, s.Color) {
	switch kind {
	case applog.CrashKindRuntime, applog.CrashKindFatalError:
		return p.DangerSoft, p.Danger
	case applog.CrashKindUncleanExit, applog.CrashKindNativeStderr:
		return p.WarningSoft, p.Warning
	default:
		return p.AccentSoft, p.Accent
	}
}

func logLevelColors(p uikit.Palette, lvl applog.Level) (s.Color, s.Color) {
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
