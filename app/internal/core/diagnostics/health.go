package diagnostics

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/kit/applog"
)

// HealthSummary 汇总日志与崩溃落盘目录的实时健康指标（可供设置界面与诊断报告展示）
type HealthSummary struct {
	LogsDir         string    `json:"logsDir"`
	CrashesDir      string    `json:"crashesDir"`
	ActiveLogPath   string    `json:"activeLogPath"`
	Level           string    `json:"level"`
	CrashCaptureOn  bool      `json:"crashCaptureOn"`
	ActiveLogBytes  int64     `json:"activeLogBytes"`
	ArchiveCount    int       `json:"archiveCount"`
	ArchiveBytes    int64     `json:"archiveBytes"`
	CrashCount      int       `json:"crashCount"`
	CrashBytes      int64     `json:"crashBytes"`
	TotalDiskBytes  int64     `json:"totalDiskBytes"`
	BufferedEntries int       `json:"bufferedEntries"`
	WarnCount       uint64    `json:"warnCount"`
	ErrorCount      uint64    `json:"errorCount"`
	WriteErrors     uint64    `json:"writeErrors"`
	LastWriteError  string    `json:"lastWriteError,omitempty"`
	LatestCrashFile string    `json:"latestCrashFile,omitempty"`
	LatestCrashAt   time.Time `json:"latestCrashAt,omitempty"`
}

// InspectHealth 结合全局运行态统计与指定日志目录扫描实时日志/崩溃磁盘健康状态
func InspectHealth(logsDir string) HealthSummary {
	st := applog.ActiveStats()
	dir := strings.TrimSpace(logsDir)
	if dir == "" {
		dir = st.LogsDir
	}
	crashesDir := ""
	if dir != "" {
		crashesDir = filepath.Join(dir, "crashes")
	}

	h := HealthSummary{
		LogsDir:         dir,
		CrashesDir:      crashesDir,
		ActiveLogPath:   st.ActiveLogPath,
		Level:           st.Level.String(),
		CrashCaptureOn:  st.CrashCaptureOn,
		ActiveLogBytes:  st.ActiveLogBytes,
		ArchiveCount:    st.ArchiveCount,
		ArchiveBytes:    st.ArchiveBytes,
		BufferedEntries: st.BufferedEntries,
		WarnCount:       st.WarnCount,
		ErrorCount:      st.ErrorCount,
		WriteErrors:     st.WriteErrors,
		LastWriteError:  st.LastWriteError,
	}

	// 若调用方传入独立目录（如单元测试），以该目录真实磁盘统计为准
	if dir != "" && !strings.EqualFold(filepath.Clean(dir), filepath.Clean(st.LogsDir)) {
		h.ActiveLogPath = filepath.Join(dir, "app.jsonl")
		h.ActiveLogBytes, h.ArchiveCount, h.ArchiveBytes = scanLogDiskDir(dir)
	}

	if crashesDir != "" {
		if reports, err := applog.ListCrashReports(crashesDir); err == nil {
			h.CrashCount = len(reports)
			for _, r := range reports {
				h.CrashBytes += r.SizeBytes
			}
			if len(reports) > 0 {
				h.LatestCrashFile = reports[0].FileName
				h.LatestCrashAt = reports[0].OccurredAt
			}
		}
	}
	h.TotalDiskBytes = h.ActiveLogBytes + h.ArchiveBytes + h.CrashBytes
	return h
}

func scanLogDiskDir(logsDir string) (activeBytes int64, archiveCount int, archiveBytes int64) {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return 0, 0, 0
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		name := e.Name()
		fullPath := filepath.Join(logsDir, name)
		isGzip := strings.HasSuffix(strings.ToLower(name), ".gz")
		switch {
		case applog.IsActiveLogFileName(name):
			activeBytes += info.Size()
		case applog.IsManagedLogArchiveName(name) && applog.IsOwnedLogFile(fullPath, isGzip):
			archiveCount++
			archiveBytes += info.Size()
		}
	}
	return activeBytes, archiveCount, archiveBytes
}
