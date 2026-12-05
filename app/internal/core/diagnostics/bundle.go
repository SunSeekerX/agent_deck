package diagnostics

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/buildinfo"
	"agent_deck/internal/kit/applog"
	"github.com/BurntSushi/toml"
)

const (
	maxBundleTotalBytes    = 24 * 1024 * 1024  // 诊断包最大包含 24MB 原始数据，避免打包巨型归档
	maxSingleLogBytes      = 6 * 1024 * 1024   // 单个未压缩日志最多收录尾部 6MB
	maxGzipDecompressBytes = 256 * 1024 * 1024 // gzip 解压安全上限，防异常归档膨胀
	maxArchiveFiles        = 5                 // 最多收录最近 5 份 app 历史轮转日志
	maxMCPArchiveFiles     = 3                 // 最多收录最近 3 份 MCP 历史轮转日志
	maxCrashReportFiles    = 15                // 最多收录最近 15 份崩溃报告
	bundleReadmeFileName   = "README.txt"
)

// BundleOptions 指定一键导出脱敏诊断包的来源与快照信息
type BundleOptions struct {
	Snapshot   buildinfo.Snapshot
	LogsDir    string
	ConfigPath string
	RecentLogs []applog.Entry
}

// BundleSummary 汇总本次导出的脱敏诊断包内容清单
type BundleSummary struct {
	OutputPath     string    `json:"outputPath"`
	SizeBytes      int64     `json:"sizeBytes"`
	FileCount      int       `json:"fileCount"`
	LogFileCount   int       `json:"logFileCount"`
	CrashFileCount int       `json:"crashFileCount"`
	CreatedAt      time.Time `json:"createdAt"`
}

// DefaultBundleFileName 生成带时间戳的默认诊断包文件名
func DefaultBundleFileName(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return fmt.Sprintf("agent_deck_diagnostics_%s.zip", now.Format("20060102_150405"))
}

// ExportDiagnosticBundle 将构建快照、运行态摘要、深度脱敏后的 config.toml、近期运行日志与崩溃报告原子打包为 ZIP 文件
func ExportDiagnosticBundle(ctx context.Context, opts BundleOptions, destZipPath string) (BundleSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dest := strings.TrimSpace(destZipPath)
	if dest == "" {
		return BundleSummary{}, fmt.Errorf("diagnostics: destination zip path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return BundleSummary{}, err
	}
	_ = applog.Sync()
	logsDir := strings.TrimSpace(opts.LogsDir)
	if logsDir == "" {
		logsDir = strings.TrimSpace(opts.Snapshot.LogsDir)
	}
	if logsDir == "" {
		logsDir = applog.LogsDir()
	}
	crashesDir := ""
	if logsDir != "" {
		crashesDir = filepath.Join(logsDir, "crashes")
	}

	f, err := os.CreateTemp(filepath.Dir(dest), ".agent_deck_diagnostics_*.tmp")
	if err != nil {
		return BundleSummary{}, err
	}
	tmpPath := f.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	defer f.Close()
	zw := zip.NewWriter(f)
	defer zw.Close()
	now := time.Now().UTC()
	summary := BundleSummary{OutputPath: dest, CreatedAt: now}
	var usedBytes int64
	type manifestItem struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Bytes  int    `json:"bytes,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	var manifest []manifestItem
	const manifestReserve = 64 * 1024
	write := func(name string, data []byte, truncated bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if usedBytes+int64(len(data)) > maxBundleTotalBytes {
			return fmt.Errorf("diagnostics: bundle byte budget exhausted")
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: filepath.ToSlash(name), Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		usedBytes += int64(len(data))
		summary.FileCount++
		status := "included"
		if truncated {
			status = "truncated"
		}
		manifest = append(manifest, manifestItem{Name: name, Status: status, Bytes: len(data)})
		return nil
	}
	omit := func(name, reason string) {
		manifest = append(manifest, manifestItem{Name: name, Status: "omitted", Reason: reason})
	}
	clip := func(data []byte, limit int) ([]byte, bool) {
		if len(data) <= limit {
			return data, false
		}
		for limit > 0 && !utf8.RuneStart(data[limit]) {
			limit--
		}
		return data[:limit], true
	}

	readme := fmt.Sprintf("AgentDeck Diagnostic Bundle\nGenerated: %s\nVersion: %s\nConfiguration credentials and recognized log secrets are redacted. Invalid configuration is omitted.\nSee export_manifest.json for truncation, omissions and selection limits.\n", now.Format(time.RFC3339), opts.Snapshot.DisplayVersion)
	if err := write(bundleReadmeFileName, []byte(readme), false); err != nil {
		return BundleSummary{}, err
	}
	md, trimmed := clip([]byte(applog.RedactString(opts.Snapshot.FormatDiagnosticMarkdown())), 256*1024)
	if err := write("diagnostics.md", md, trimmed); err != nil {
		return BundleSummary{}, err
	}

	crashes, _ := applog.ListCrashReports(crashesDir)
	health := InspectHealth(logsDir)
	snapshot := map[string]any{
		"generatedAt": now.Format(time.RFC3339), "version": opts.Snapshot.DisplayVersion,
		"buildCommit": opts.Snapshot.BuildCommit, "buildTime": opts.Snapshot.BuildTime,
		"profile": opts.Snapshot.Runtime.BuildProfile, "dataMode": opts.Snapshot.DataMode,
		"host": opts.Snapshot.Host, "storage": opts.Snapshot.Storage, "logging": health, "crashes": crashes,
		"runtime": map[string]any{"pid": opts.Snapshot.Runtime.PID, "goVersion": opts.Snapshot.Runtime.GoVersion,
			"goos": opts.Snapshot.Runtime.GOOS, "goarch": opts.Snapshot.Runtime.GOARCH,
			"heapBytes": opts.Snapshot.Runtime.HeapAllocBytes, "sysBytes": opts.Snapshot.Runtime.SysMemBytes,
			"goroutines": opts.Snapshot.Runtime.NumGoroutine, "buildTags": opts.Snapshot.Runtime.BuildTags,
			"uptimeSec": int64(opts.Snapshot.Runtime.Uptime.Seconds())},
	}
	if raw, err := json.MarshalIndent(snapshot, "", "  "); err == nil && len(raw) <= 512*1024 {
		if err := write("runtime_snapshot.json", raw, false); err != nil {
			return BundleSummary{}, err
		}
	} else {
		omit("runtime_snapshot.json", "snapshot exceeded its byte budget or could not be encoded")
	}
	cfgPath := strings.TrimSpace(opts.ConfigPath)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(opts.Snapshot.ConfigPath)
	}
	if cfgPath != "" {
		cfgFile, err := os.Open(cfgPath)
		if err != nil {
			omit("config_redacted.toml", "configuration could not be read")
		} else {
			raw, err := io.ReadAll(io.LimitReader(cfgFile, 1024*1024+1))
			_ = cfgFile.Close()
			if err != nil || len(raw) > 1024*1024 {
				omit("config_redacted.toml", "configuration unreadable or over 1 MiB")
			} else {
				redacted := []byte(RedactTOMLConfig(string(raw)))
				if len(redacted) > 2*1024*1024 {
					omit("config_redacted.toml", "redacted configuration exceeded its byte budget")
				} else if err := write("config_redacted.toml", redacted, false); err != nil {
					return BundleSummary{}, err
				}
			}
		}
	}

	// Crash evidence is written before ordinary logs and cannot be crowded out by them.
	for i, report := range crashes {
		name := "crashes/" + report.FileName
		if i >= maxCrashReportFiles {
			omit(name, "older than the selected recent crash reports")
			continue
		}
		if err := ctx.Err(); err != nil {
			return BundleSummary{}, err
		}
		content, truncated, err := applog.ReadCrashReport(report.FilePath)
		if err != nil {
			omit(name, "crash report could not be read")
			continue
		}
		crashData, clipped := clip([]byte(content), 512*1024)
		if err := write(name, crashData, truncated || clipped); err != nil {
			return BundleSummary{}, err
		}
		summary.CrashFileCount++
	}

	recent := opts.RecentLogs
	if len(recent) == 0 {
		recent = applog.Recent(applog.EntryFilter{MinLevel: applog.LevelDebug, Limit: 1000})
	}
	if len(recent) > 0 {
		var lines []string
		remaining := 1024 * 1024
		truncated := false
		for i := len(recent) - 1; i >= 0; i-- {
			line := []byte(recent[i].FormatLine(time.UTC) + "\n")
			if len(line) > remaining {
				truncated = true
				break
			}
			lines = append(lines, string(line))
			remaining -= len(line)
		}
		for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
			lines[i], lines[j] = lines[j], lines[i]
		}
		if err := write("logs/recent_memory.log", []byte(strings.Join(lines, "")), truncated); err != nil {
			return BundleSummary{}, err
		}
		summary.LogFileCount++
	}

	var appLogs, mcpLogs []bundleLogCandidate
	for _, logFile := range collectLogFilesForBundle(logsDir) {
		if strings.HasPrefix(strings.ToLower(logFile.name), "mcp_serve") {
			mcpLogs = append(mcpLogs, logFile)
		} else {
			appLogs = append(appLogs, logFile)
		}
	}
	remaining := int64(maxBundleTotalBytes-manifestReserve) - usedBytes
	appBudget, mcpBudget := remaining, int64(0)
	if len(mcpLogs) > 0 {
		if len(appLogs) > 0 {
			mcpBudget = remaining / 2
			appBudget = remaining - mcpBudget
		} else {
			appBudget = 0
			mcpBudget = remaining
		}
	}
	writeLogs := func(files []bundleLogCandidate, budget int64) error {
		for i, logFile := range files {
			name := "logs/" + strings.TrimSuffix(logFile.name, ".gz")
			limit := min(int64(maxSingleLogBytes), budget/int64(len(files)-i))
			if limit <= 0 {
				omit(name, "log category byte budget exhausted")
				continue
			}
			data, truncated, err := readLogTailForBundle(ctx, logFile.path, logFile.isGzip, limit)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				omit(name, "log could not be read completely")
				continue
			}
			if len(data) == 0 {
				omit(name, "no complete log record fits the byte budget")
				continue
			}
			if int64(len(data)) > limit {
				omit(name, "redacted log exceeded the byte budget")
				continue
			}
			if err := write(name, data, truncated); err != nil {
				return err
			}
			budget -= int64(len(data))
			summary.LogFileCount++
		}
		return nil
	}
	if err := writeLogs(appLogs, appBudget); err != nil {
		return BundleSummary{}, err
	}
	if err := writeLogs(mcpLogs, mcpBudget); err != nil {
		return BundleSummary{}, err
	}
	rawManifest, err := json.MarshalIndent(map[string]any{"files": manifest, "maxUncompressedBytes": maxBundleTotalBytes, "maxAppArchives": maxArchiveFiles, "maxMCPArchives": maxMCPArchiveFiles, "maxCrashReports": maxCrashReportFiles}, "", "  ")
	if err != nil {
		return BundleSummary{}, err
	}
	if len(rawManifest) > manifestReserve {
		return BundleSummary{}, fmt.Errorf("diagnostics: export manifest too large")
	}
	if err := write("export_manifest.json", rawManifest, false); err != nil {
		return BundleSummary{}, err
	}
	if err := zw.Close(); err != nil {
		return BundleSummary{}, err
	}
	if err := f.Sync(); err != nil {
		return BundleSummary{}, err
	}
	if err := f.Close(); err != nil {
		return BundleSummary{}, err
	}
	if err := ctx.Err(); err != nil {
		return BundleSummary{}, err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return BundleSummary{}, err
	}
	committed = true
	if st, err := os.Stat(dest); err == nil {
		summary.SizeBytes = st.Size()
	}
	return summary, nil
}

type bundleLogCandidate struct {
	path    string
	name    string
	modTime time.Time
	isGzip  bool
	active  bool
}

func collectLogFilesForBundle(logsDir string) []bundleLogCandidate {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return nil
	}
	var active []bundleLogCandidate
	var appArchives []bundleLogCandidate
	var mcpArchives []bundleLogCandidate
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		low := strings.ToLower(name)
		fullPath := filepath.Join(logsDir, name)
		isGzip := strings.HasSuffix(low, ".gz")
		isActive := applog.IsActiveLogFileName(name)
		isArchive := !isActive && applog.IsManagedLogArchiveName(name)
		if !isActive && !isArchive {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.Size() == 0 {
			continue
		}
		if !applog.IsOwnedLogFile(fullPath, isGzip) {
			continue
		}
		cand := bundleLogCandidate{
			path:    fullPath,
			name:    name,
			modTime: info.ModTime(),
			isGzip:  isGzip,
			active:  isActive,
		}
		if isActive {
			active = append(active, cand)
		} else if strings.HasPrefix(low, "mcp_serve_") {
			mcpArchives = append(mcpArchives, cand)
		} else {
			appArchives = append(appArchives, cand)
		}
	}
	sortNewest := func(list []bundleLogCandidate) {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].modTime.Equal(list[j].modTime) {
				return list[i].modTime.After(list[j].modTime)
			}
			return list[i].name > list[j].name
		})
	}
	sort.Slice(active, func(i, j int) bool {
		if strings.EqualFold(active[i].name, "app.jsonl") != strings.EqualFold(active[j].name, "app.jsonl") {
			return strings.EqualFold(active[i].name, "app.jsonl")
		}
		if !active[i].modTime.Equal(active[j].modTime) {
			return active[i].modTime.After(active[j].modTime)
		}
		return active[i].name > active[j].name
	})
	sortNewest(appArchives)
	sortNewest(mcpArchives)
	if len(appArchives) > maxArchiveFiles {
		appArchives = appArchives[:maxArchiveFiles]
	}
	if len(mcpArchives) > maxMCPArchiveFiles {
		mcpArchives = mcpArchives[:maxMCPArchiveFiles]
	}
	// 限制活跃 MCP 日志数量以防历史多进程占满诊断包（保留最新 3 份活跃文件）
	if len(active) > 4 {
		active = active[:4]
	}
	out := make([]bundleLogCandidate, 0, len(active)+len(appArchives)+len(mcpArchives))
	out = append(out, active...)
	out = append(out, appArchives...)
	out = append(out, mcpArchives...)
	return out
}

func readRedactedLogForBundle(path string, isGzip bool, maxBytes int64) ([]byte, error) {
	data, _, err := readLogTailForBundle(context.Background(), path, isGzip, maxBytes)
	return data, err
}

type contextLogReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextLogReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func readLogTailForBundle(ctx context.Context, path string, isGzip bool, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	var raw []byte
	var truncated bool
	if isGzip {
		gr, err := gzip.NewReader(f)
		if err != nil {
			return nil, false, err
		}
		defer gr.Close()
		raw, truncated, err = readTailFromStream(contextLogReader{ctx, gr}, maxBytes, maxGzipDecompressBytes)
		if err != nil {
			return nil, truncated, err
		}
	} else {
		st, err := f.Stat()
		if err != nil {
			return nil, false, err
		}
		truncated = st.Size() > maxBytes
		if truncated {
			if _, err = f.Seek(st.Size()-maxBytes, io.SeekStart); err != nil {
				return nil, false, err
			}
		}
		raw, err = io.ReadAll(io.LimitReader(contextLogReader{ctx, f}, maxBytes))
		if err != nil {
			return nil, truncated, err
		}
	}
	if truncated {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
			raw = raw[idx+1:]
		} else {
			raw = nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, truncated, err
	}
	return []byte(applog.RedactString(string(raw))), truncated, nil
}

// readTailFromStream 以 O(maxBytes) 有界环形缓冲流式读取任意长度流（如 gzip 解压流）的最新尾部 maxBytes 字节
func readTailFromStream(r io.Reader, maxBytes, maxTotalRead int64) ([]byte, bool, error) {
	if maxBytes <= 0 {
		return nil, false, nil
	}
	var (
		ring      []byte
		pos       int
		wrapped   bool
		totalRead int64
		chunk     [32 * 1024]byte
	)
	for {
		toRead := len(chunk)
		if maxTotalRead > 0 {
			rem := maxTotalRead - totalRead
			if rem <= 0 {
				wrapped = true
				break
			}
			if int64(toRead) > rem {
				toRead = int(rem)
			}
		}
		n, err := r.Read(chunk[:toRead])
		if n > 0 {
			totalRead += int64(n)
			data := chunk[:n]
			if !wrapped {
				if int64(len(ring)+len(data)) <= maxBytes {
					ring = append(ring, data...)
				} else {
					buf := make([]byte, maxBytes)
					copied := copy(buf, ring)
					ring = buf
					pos = copied % len(ring)
					writeRing := func(src []byte) {
						if len(src) >= len(ring) {
							copy(ring, src[len(src)-len(ring):])
							pos = 0
							return
						}
						first := copy(ring[pos:], src)
						if first < len(src) {
							copy(ring, src[first:])
						}
						pos = (pos + len(src)) % len(ring)
					}
					writeRing(data)
					wrapped = true
				}
			} else {
				if len(data) >= len(ring) {
					copy(ring, data[len(data)-len(ring):])
					pos = 0
				} else {
					first := copy(ring[pos:], data)
					if first < len(data) {
						copy(ring, data[first:])
					}
					pos = (pos + len(data)) % len(ring)
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			if !wrapped {
				return ring, false, err
			}
			out := make([]byte, len(ring))
			n1 := copy(out, ring[pos:])
			copy(out[n1:], ring[:pos])
			return out, true, err
		}
	}
	if !wrapped {
		return ring, false, nil
	}
	out := make([]byte, len(ring))
	n1 := copy(out, ring[pos:])
	copy(out[n1:], ring[:pos])
	return out, true, nil
}

// RedactTOMLConfig parses configuration before redaction so quoted keys, inline tables
// and multiline values have the same meaning as they do when the application loads them.
func RedactTOMLConfig(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var document map[string]any
	if _, err := toml.Decode(raw, &document); err != nil {
		return "# Configuration omitted: invalid TOML could not be safely redacted.\n"
	}
	redactConfigMap(document, false)
	var out bytes.Buffer
	if err := toml.NewEncoder(&out).Encode(document); err != nil {
		return "# Configuration omitted: redacted TOML could not be encoded.\n"
	}
	return out.String()
}

func redactConfigMap(values map[string]any, secretMap bool) {
	for key, value := range values {
		if applog.IsSensitiveKey(key) || (secretMap && isLikelySecretEnvName(key)) {
			if text, ok := value.(string); !ok || text != "" {
				values[key] = applog.RedactedToken
			}
			continue
		}
		normalized := strings.ToLower(key)
		childSecrets := normalized == "env" || normalized == "headers" || normalized == "extra_headers"
		values[key] = redactConfigValue(value, childSecrets)
	}
}

func redactConfigValue(value any, secretMap bool) any {
	switch v := value.(type) {
	case string:
		return applog.RedactString(v)
	case map[string]any:
		redactConfigMap(v, secretMap)
	case []map[string]any:
		for _, item := range v {
			redactConfigMap(item, secretMap)
		}
	case []any:
		for i, item := range v {
			v[i] = redactConfigValue(item, secretMap)
		}
	}
	return value
}

func isLikelySecretEnvName(k string) bool {
	u := strings.ToUpper(strings.TrimSpace(k))
	for _, marker := range []string{"KEY", "TOKEN", "SECRET", "PASS", "AUTH", "COOKIE", "CREDENTIAL"} {
		if strings.Contains(u, marker) {
			return true
		}
	}
	return false
}
