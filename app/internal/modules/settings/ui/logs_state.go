package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/diagnostics"
	"agent_deck/internal/core/host"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type liveLogRow struct {
	entry applog.Entry
	line  string
}

type logsUIState struct {
	Health                 diagnostics.HealthSummary
	HealthLoaded           bool
	HealthLoading          bool
	Crashes                []applog.CrashReport
	CrashesLoading         bool
	SelectedCrashFile      string
	SelectedCrashPath      string
	SelectedCrashContent   string
	SelectedCrashTruncated bool
	SelectedCrashLoading   bool
	SelectedCrashErr       string
	LevelFilter            string // all | debug | info | warn | error
	SearchQuery            string
	Paused                 bool
	PausedSnapshot         []applog.Entry
	liveTickSig            *ui.Signal[uint64]
	pausedRev              uint64
	liveCacheValid         bool
	liveCachePaused        bool
	liveCachePausedRev     uint64
	liveCachePausedLen     int
	liveCachePausedFirst   uint64
	liveCachePausedLast    uint64
	liveCacheTotalSeq      uint64
	liveCacheBuffered      int
	liveCacheLevel         string
	liveCacheQuery         string
	liveCachePrivacyMask   bool
	liveCacheEntries       []applog.Entry
	liveCacheLines         []string
	liveCacheRows          []liveLogRow
	ExportBusy             bool
	ExportLastPath         string
	ExportLastDesc         string
	ExportErr              string
	unsubLog               func()
	liveWatchActive        atomic.Bool
	subClosed              atomic.Bool
	winRef                 atomic.Pointer[mygo.Window]
	invalidatePending      atomic.Bool
}

func (m *Controller) liveLogTick() *ui.Signal[uint64] {
	if m.logs.liveTickSig == nil {
		m.logs.liveTickSig = ui.NewSignal[uint64](0)
	}
	return m.logs.liveTickSig
}

func (m *Controller) bumpLiveLogs() {
	sig := m.liveLogTick()
	sig.Set(sig.Peek() + 1)
}

func (m *Controller) syncLogsWatchState(viewing bool) {
	if m.host != nil {
		m.logs.winRef.Store(m.host.Window())
	} else {
		m.logs.winRef.Store(nil)
	}
	m.logs.liveWatchActive.Store(viewing && !m.logs.Paused)
}

func (m *Controller) initLogSubscription() {
	if m.logs.unsubLog != nil {
		m.logs.unsubLog()
		m.logs.unsubLog = nil
	}
	if m.logs.LevelFilter == "" {
		m.logs.LevelFilter = "all"
	}
	m.logs.subClosed.Store(false)
	m.syncLogsWatchState(false)
	m.logs.unsubLog = applog.Subscribe(func() {
		if m.logs.subClosed.Load() || !m.logs.liveWatchActive.Load() {
			return
		}
		win := m.logs.winRef.Load()
		if win == nil || win.IsDestroyed() {
			return
		}
		if m.logs.invalidatePending.CompareAndSwap(false, true) {
			time.AfterFunc(120*time.Millisecond, func() {
				m.logs.invalidatePending.Store(false)
				if m.logs.subClosed.Load() || !m.logs.liveWatchActive.Load() {
					return
				}
				if w := m.logs.winRef.Load(); w != nil && !w.IsDestroyed() {
					w.Update(func() {
						m.bumpLiveLogs()
					})
				}
			})
		}
	})
}

func (m *Controller) stopLogSubscription() {
	m.logs.subClosed.Store(true)
	m.logs.liveWatchActive.Store(false)
	m.logs.winRef.Store(nil)
	if m.logs.unsubLog != nil {
		m.logs.unsubLog()
		m.logs.unsubLog = nil
	}
}

func (m *Controller) resolvedLogsDir() string {
	if m.host != nil {
		if dir := strings.TrimSpace(m.host.Layout().LogsDir); dir != "" {
			return dir
		}
		if root := strings.TrimSpace(m.host.DataDir()); root != "" {
			return filepath.Join(root, "logs")
		}
	}
	return applog.LogsDir()
}

func (m *Controller) ensureLogsLoaded() {
	if m.logs.LevelFilter == "" {
		m.logs.LevelFilter = "all"
	}
	if !m.logs.HealthLoaded && !m.logs.HealthLoading {
		m.refreshLogsAndCrashesAsync()
	}
}

func (m *Controller) refreshLogsAndCrashesAsync() {
	if m.logs.HealthLoading {
		return
	}
	logsDir := ""
	if !m.isDemo() {
		logsDir = m.resolvedLogsDir()
	}
	m.logs.HealthLoading = true
	m.logs.CrashesLoading = true
	go func() {
		defer applog.Recover("settings.logs", "refresh_logs_and_crashes", nil)
		health := diagnostics.InspectHealth(logsDir)
		var crashes []applog.CrashReport
		if logsDir != "" {
			crashes, _ = applog.ListCrashReports(filepath.Join(logsDir, "crashes"))
		}
		m.updateUI(func() {
			m.logs.Health = health
			m.logs.HealthLoaded = true
			m.logs.HealthLoading = false
			m.logs.Crashes = crashes
			m.logs.CrashesLoading = false

			// 若当前选中的崩溃文件已被删除则清空预览；否则如无选中且有报告则默认预览最新一份
			if m.logs.SelectedCrashFile != "" {
				stillExists := false
				for _, r := range crashes {
					if r.FileName == m.logs.SelectedCrashFile {
						stillExists = true
						break
					}
				}
				if !stillExists {
					m.logs.SelectedCrashFile = ""
					m.logs.SelectedCrashPath = ""
					m.logs.SelectedCrashContent = ""
					m.logs.SelectedCrashTruncated = false
					m.logs.SelectedCrashErr = ""
				}
			}
			if m.logs.SelectedCrashFile == "" && len(crashes) > 0 {
				m.selectCrashReportAsync(crashes[0])
			}
		})
	}()
}

func (m *Controller) selectCrashReportAsync(rep applog.CrashReport) {
	if strings.TrimSpace(rep.FilePath) == "" {
		return
	}
	m.logs.SelectedCrashFile = rep.FileName
	m.logs.SelectedCrashPath = rep.FilePath
	m.logs.SelectedCrashLoading = true
	m.logs.SelectedCrashErr = ""
	m.logsRev.Bump()
	targetFile := rep.FileName
	targetPath := rep.FilePath
	go func() {
		defer applog.Recover("settings.logs", "read_crash_report", nil)
		content, trunc, err := applog.ReadCrashReport(targetPath)
		m.updateUI(func() {
			if m.logs.SelectedCrashFile != targetFile {
				return
			}
			m.logs.SelectedCrashLoading = false
			if err != nil {
				m.logs.SelectedCrashErr = i18n.FormatError(err)
				m.logs.SelectedCrashContent = ""
				return
			}
			m.logs.SelectedCrashContent = content
			m.logs.SelectedCrashTruncated = trunc
			m.logs.SelectedCrashErr = ""
		})
	}()
}

func (m *Controller) copySelectedCrashReport() {
	content := strings.TrimSpace(m.logs.SelectedCrashContent)
	if content == "" {
		return
	}
	m.copyToClipboard(i18n.T("t_logs_crashes_btn_copy"), content)
}

func (m *Controller) openCrashFileInExplorer(path string) {
	p := strings.TrimSpace(path)
	if p == "" {
		return
	}
	if err := registry.OpenInExplorer(p); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) openActiveLogFileInExplorer() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_data_dir_notice"), "info")
		return
	}
	_ = applog.Sync()
	target := strings.TrimSpace(m.logs.Health.ActiveLogPath)
	if target == "" {
		target = applog.ActiveLogPath()
	}
	if target == "" {
		if dir := m.resolvedLogsDir(); dir != "" {
			target = filepath.Join(dir, "app.jsonl")
		}
	}
	if target == "" {
		return
	}
	if _, err := os.Stat(target); err != nil {
		m.openAppLogsFolder()
		return
	}
	if err := registry.OpenInExplorer(target); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) deleteCrashReportAsync(fileName string) {
	if m.isDemo() || strings.TrimSpace(fileName) == "" {
		return
	}
	crashesDir := filepath.Join(m.resolvedLogsDir(), "crashes")
	go func() {
		defer applog.Recover("settings.logs", "delete_crash_report", nil)
		err := applog.DeleteCrashReport(crashesDir, fileName)
		m.updateUI(func() {
			if err != nil {
				m.pushToast(i18n.Tf("t_common_op_failed", i18n.Args{"op": i18n.T("t_logs_crashes_btn_delete")}), i18n.FormatError(err), "error")
				return
			}
			if m.logs.SelectedCrashFile == fileName {
				m.logs.SelectedCrashFile = ""
				m.logs.SelectedCrashPath = ""
				m.logs.SelectedCrashContent = ""
			}
			m.refreshLogsAndCrashesAsync()
		})
	}()
}

func (m *Controller) requestClearAllCrashReports() {
	if m.isDemo() || len(m.logs.Crashes) == 0 || m.host == nil {
		return
	}
	count := len(m.logs.Crashes)
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_logs_crashes_clear_confirm_title"),
		Message:      i18n.Tf("t_logs_crashes_clear_confirm_msg", i18n.Args{"count": count}),
		ConfirmLabel: i18n.T("t_logs_crashes_btn_clear_all"),
		Danger:       true,
		OnConfirm: func() {
			crashesDir := filepath.Join(m.resolvedLogsDir(), "crashes")
			go func() {
				defer applog.Recover("settings.logs", "clear_crash_reports", nil)
				removed, _ := applog.ClearCrashReports(crashesDir)
				m.updateUI(func() {
					m.logs.SelectedCrashFile = ""
					m.logs.SelectedCrashPath = ""
					m.logs.SelectedCrashContent = ""
					m.pushToast(i18n.T("t_logs_crashes_cleared_title"), formatCountBadge(removed), "success")
					m.refreshLogsAndCrashesAsync()
				})
			}()
		},
	})
}

func (m *Controller) clearOldLogArchivesAsync() {
	if m.isDemo() {
		return
	}
	go func() {
		defer applog.Recover("settings.logs", "clear_log_archives", nil)
		removed, freed := applog.ClearOldArchives()
		m.updateUI(func() {
			m.pushToast(
				i18n.T("t_logs_archives_cleared_title"),
				i18n.Tf("t_logs_archives_cleared_desc", i18n.Args{"count": removed, "size": formatByteSize(freed)}),
				"success",
			)
			m.refreshLogsAndCrashesAsync()
		})
	}()
}

func (m *Controller) exportDiagnosticBundleAsync() {
	if m.logs.ExportBusy {
		return
	}
	m.ensureAboutSnapshotLoaded()
	snap := m.about.Snapshot
	logsDir := ""
	cfgPath := ""
	if !m.isDemo() {
		logsDir = m.resolvedLogsDir()
		if m.host != nil {
			cfgPath = m.host.ConfigPath()
		}
	}
	defaultDir := logsDir
	if defaultDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			defaultDir = home
		}
	}
	defaultPath := filepath.Join(defaultDir, diagnostics.DefaultBundleFileName(time.Now()))
	var parentWin *mygo.Window
	if m.host != nil {
		parentWin = m.host.Window()
	}
	opts := mygo.SaveDialogOptions{
		Parent:            parentWin,
		Title:             i18n.T("t_logs_export_dialog_title"),
		DefaultPath:       defaultPath,
		Filters:           []mygo.FileFilter{{Name: "ZIP Archive", Extensions: []string{"zip"}}},
		CreateDirectories: true,
	}

	m.logs.ExportBusy = true
	m.logs.ExportErr = ""
	go func() {
		defer applog.Recover("settings.logs", "export_diagnostic_bundle", nil)
		dst, derr := mygo.Dialog.Save(opts)
		if derr != nil || strings.TrimSpace(dst) == "" {
			m.updateUI(func() {
				m.logs.ExportBusy = false
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		sum, err := diagnostics.ExportDiagnosticBundle(ctx, diagnostics.BundleOptions{
			Snapshot:   snap,
			LogsDir:    logsDir,
			ConfigPath: cfgPath,
		}, dst)
		cancel()
		m.updateUI(func() {
			m.logs.ExportBusy = false
			if err != nil {
				m.logs.ExportErr = i18n.FormatError(err)
				m.pushToast(i18n.T("t_logs_export_failed_title"), m.logs.ExportErr, "error")
				return
			}
			m.logs.ExportErr = ""
			m.logs.ExportLastPath = sum.OutputPath
			m.logs.ExportLastDesc = i18n.Tf("t_logs_export_ok_desc", i18n.Args{
				"files": sum.FileCount,
				"size":  formatByteSize(sum.SizeBytes),
				"path":  sum.OutputPath,
			})
			m.pushToast(i18n.T("t_logs_export_ok_title"), m.logs.ExportLastDesc, "success")
		})
	}()
}

func (m *Controller) updateLoggingConfig(fn func(*appcfg.LoggingConfig)) {
	m.changeLoggingConfig(fn, false)
}

func (m *Controller) chooseLoggingLevel(level string) {
	m.changeLoggingConfig(func(c *appcfg.LoggingConfig) { c.Level = level; c.Configured = true }, true)
}

func (m *Controller) changeLoggingConfig(fn func(*appcfg.LoggingConfig), explicitLevel bool) {
	if fn == nil {
		return
	}
	before := m.cfg().Logging
	m.updateConfig(func(c *appcfg.Config) {
		c.Logging.Normalize()
		fn(&c.Logging)
		if c.Logging.Level != before.Level {
			c.Logging.Configured = true
		}
		c.Logging.Normalize()
	})
	lg := m.cfg().Logging
	level := applog.CurrentLevel()
	reason := "logging_policy"
	if explicitLevel || lg.Level != before.Level || lg.Configured != before.Configured {
		level = applog.ParseLevel(lg.EffectiveLevel(m.host != nil && m.host.IsDev(), ""))
		reason = "logging"
	}
	applog.Configure(level, lg.MaxSizeMB, lg.MaxFiles, lg.MaxAgeDays, lg.Compress, lg.KeepCrashReports)
	m.saveConfigAsync()
	if m.host != nil {
		uistore.Publish(m.host.Events(), host.ConfigChangedEvent{Reason: reason})
	}
	m.logs.Health.Level = applog.CurrentLevel().String()
	m.logsRev.Bump()
}

func (m *Controller) filteredLiveLogs() []applog.Entry {
	entries, _ := m.filteredLiveLogsWithLines()
	return entries
}

func (m *Controller) filteredLiveLogsWithLines() ([]applog.Entry, []string) {
	if m.logs.Paused {
		pLen := len(m.logs.PausedSnapshot)
		var firstSeq, lastSeq uint64
		if pLen > 0 {
			firstSeq = m.logs.PausedSnapshot[0].Seq
			lastSeq = m.logs.PausedSnapshot[pLen-1].Seq
		}
		if m.logs.liveCacheValid &&
			m.logs.liveCachePaused &&
			m.logs.liveCachePausedRev == m.logs.pausedRev &&
			m.logs.liveCachePausedLen == pLen &&
			m.logs.liveCachePausedFirst == firstSeq &&
			m.logs.liveCachePausedLast == lastSeq &&
			m.logs.liveCacheLevel == m.logs.LevelFilter &&
			m.logs.liveCacheQuery == m.logs.SearchQuery &&
			m.logs.liveCachePrivacyMask == m.privacyMask() {
			return m.logs.liveCacheEntries, m.logs.liveCacheLines
		}
		masked := m.privacyMask()
		entries := filterEntriesClientSide(m.logs.PausedSnapshot, m.logs.LevelFilter, m.logs.SearchQuery)
		lines := buildCompactLogLines(entries, masked)
		rows := buildLiveLogRows(entries, lines)
		m.logs.liveCacheValid = true
		m.logs.liveCachePaused = true
		m.logs.liveCachePausedRev = m.logs.pausedRev
		m.logs.liveCachePausedLen = pLen
		m.logs.liveCachePausedFirst = firstSeq
		m.logs.liveCachePausedLast = lastSeq
		m.logs.liveCacheLevel = m.logs.LevelFilter
		m.logs.liveCacheQuery = m.logs.SearchQuery
		m.logs.liveCachePrivacyMask = masked
		m.logs.liveCacheEntries = entries
		m.logs.liveCacheLines = lines
		m.logs.liveCacheRows = rows
		return entries, lines
	}

	stats := applog.LiveMemoryStats()
	masked := m.privacyMask()
	if m.logs.liveCacheValid &&
		!m.logs.liveCachePaused &&
		m.logs.liveCacheTotalSeq == stats.TotalLogged &&
		m.logs.liveCacheBuffered == stats.BufferedEntries &&
		m.logs.liveCacheLevel == m.logs.LevelFilter &&
		m.logs.liveCacheQuery == m.logs.SearchQuery &&
		m.logs.liveCachePrivacyMask == masked {
		return m.logs.liveCacheEntries, m.logs.liveCacheLines
	}

	f := applog.EntryFilter{
		MinLevel: applog.LevelDebug,
		Query:    m.logs.SearchQuery,
		Limit:    200,
		Newest:   true,
	}
	switch strings.ToLower(strings.TrimSpace(m.logs.LevelFilter)) {
	case "debug":
		f.MinLevel = applog.LevelDebug
		f.ExactOnly = true
	case "info":
		f.MinLevel = applog.LevelInfo
		f.ExactOnly = true
	case "warn":
		f.MinLevel = applog.LevelWarn
		f.ExactOnly = true
	case "error":
		f.MinLevel = applog.LevelError
		f.ExactOnly = true
	}
	entries := applog.Recent(f)
	lines := buildCompactLogLines(entries, masked)
	rows := buildLiveLogRows(entries, lines)
	m.logs.liveCacheValid = true
	m.logs.liveCachePaused = false
	m.logs.liveCacheTotalSeq = stats.TotalLogged
	m.logs.liveCacheBuffered = stats.BufferedEntries
	m.logs.liveCacheLevel = m.logs.LevelFilter
	m.logs.liveCacheQuery = m.logs.SearchQuery
	m.logs.liveCachePrivacyMask = masked
	m.logs.liveCacheEntries = entries
	m.logs.liveCacheLines = lines
	m.logs.liveCacheRows = rows
	return entries, lines
}

func (m *Controller) filteredLiveLogRows() []liveLogRow {
	_, _ = m.filteredLiveLogsWithLines()
	return m.logs.liveCacheRows
}

func buildLiveLogRows(entries []applog.Entry, lines []string) []liveLogRow {
	if len(entries) == 0 {
		return nil
	}
	rows := make([]liveLogRow, len(entries))
	for i, e := range entries {
		line := e.Message
		if i < len(lines) {
			line = lines[i]
		}
		rows[i] = liveLogRow{entry: e, line: line}
	}
	return rows
}

func buildCompactLogLines(entries []applog.Entry, masked bool) []string {
	if len(entries) == 0 {
		return nil
	}
	lines := make([]string, len(entries))
	for i, e := range entries {
		line := e.Message
		if attrStr := formatCompactLogAttrs(e.Attrs); attrStr != "" {
			line += "  " + attrStr
		}
		if masked {
			line = privacy.MaskFreeText(privacy.MaskPath(line))
		}
		lines[i] = line
	}
	return lines
}

func (m *Controller) clearLiveLogView() {
	applog.ClearRing()
	m.logs.PausedSnapshot = nil
	m.logs.pausedRev++
	m.logs.liveCacheValid = false
	m.logsRev.Bump()
	m.bumpLiveLogs()
}

func filterEntriesClientSide(src []applog.Entry, levelFilter, query string) []applog.Entry {
	lf := strings.ToLower(strings.TrimSpace(levelFilter))
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]applog.Entry, 0, len(src))
	for _, e := range src {
		if lf != "" && lf != "all" && e.Level.String() != lf {
			continue
		}
		if q != "" {
			hay := strings.ToLower(e.Component + " " + e.Message + " " + e.Source)
			hit := strings.Contains(hay, q)
			if !hit {
				for k, v := range e.Attrs {
					if strings.Contains(strings.ToLower(k+"="+v), q) {
						hit = true
						break
					}
				}
			}
			if !hit {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

func (m *Controller) toggleLiveLogPause() {
	if m.logs.Paused {
		m.logs.Paused = false
		m.logs.PausedSnapshot = nil
		m.logs.pausedRev++
		m.logs.liveCacheValid = false
		m.syncLogsWatchState(true)
		m.logsRev.Bump()
		m.bumpLiveLogs()
		return
	}
	m.logs.Paused = true
	m.logs.pausedRev++
	m.logs.liveCacheValid = false
	m.syncLogsWatchState(false)
	m.logs.PausedSnapshot = applog.Recent(applog.EntryFilter{
		MinLevel: applog.LevelDebug,
		Limit:    400,
		Newest:   true,
	})
	m.logsRev.Bump()
	m.bumpLiveLogs()
}

func (m *Controller) copyFilteredLogs() {
	entries := m.filteredLiveLogs()
	if len(entries) == 0 {
		return
	}
	loc := m.cfg().EffectiveLocation()
	// 反向复制为时间正序，方便直接发给 AI 或排查前后因果
	ordered := make([]applog.Entry, len(entries))
	for i := range entries {
		ordered[len(entries)-1-i] = entries[i]
	}
	txt := applog.FormatEntriesText(ordered, loc)
	m.copyToClipboard(i18n.T("t_logs_live_btn_copy"), txt)
}
