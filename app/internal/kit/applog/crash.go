package applog

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// CrashReportHeader 标识 AgentDeck 标准崩溃报告头部标记（用于解析与数据重置归属核验）
	CrashReportHeader = "=== AgentDeck Crash Report ==="
	// CrashReportSchema 标识崩溃报告格式版本
	CrashReportSchema = "agent_deck.crash_report.v1"
	// SessionSentinelSchema 标识运行期会话哨兵文件格式版本
	SessionSentinelSchema = "agent_deck.log_session.v1"
	// SessionSentinelFileName 为运行期哨兵文件名，优雅退出时自动删除
	SessionSentinelFileName = "session_active.json"

	defaultKeepCrashReports = 30
	maxReadCrashBytes       = 512 * 1024
)

// CrashKind 描述崩溃/异常报告的来源类别
type CrashKind string

const (
	CrashKindPanic        CrashKind = "panic"
	CrashKindRuntime      CrashKind = "runtime_crash"
	CrashKindNativeStderr CrashKind = "native_stderr"
	CrashKindUncleanExit  CrashKind = "unclean_exit"
	CrashKindFatalError   CrashKind = "fatal_error"
)

// CrashReport 描述一份已落盘的崩溃或严重异常报告元数据
type CrashReport struct {
	ID          string    `json:"id"`
	FileName    string    `json:"fileName"`
	FilePath    string    `json:"filePath"`
	Kind        CrashKind `json:"kind"`
	Component   string    `json:"component,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	OccurredAt  time.Time `json:"occurredAt"`
	SizeBytes   int64     `json:"sizeBytes"`
	AppVersion  string    `json:"appVersion,omitempty"`
	BuildCommit string    `json:"buildCommit,omitempty"`
	PID         int       `json:"pid,omitempty"`
}

// SessionSentinel 记录当前存活桌面实例的日志与崩溃句柄位置，用于在下次启动时识别上次非正常退出
type SessionSentinel struct {
	Schema           string    `json:"schema"`
	SessionID        string    `json:"sessionId"`
	PID              int       `json:"pid"`
	ProcessCreatedAt time.Time `json:"processCreatedAt,omitempty"`
	StartedAt        time.Time `json:"startedAt"`
	AppVersion       string    `json:"appVersion,omitempty"`
	BuildCommit      string    `json:"buildCommit,omitempty"`
	BuildProfile     string    `json:"buildProfile,omitempty"`
	DataMode         string    `json:"dataMode,omitempty"`
	ActiveLogPath    string    `json:"activeLogPath,omitempty"`
	RuntimeCrashFile string    `json:"runtimeCrashFile,omitempty"`
	NativeStderrFile string    `json:"nativeStderrFile,omitempty"`
	FatalReportFile  string    `json:"fatalReportFile,omitempty"`
}

type crashRuntimeState struct {
	mu               sync.Mutex
	logsDir          string
	crashesDir       string
	sentinelPath     string
	runtimeCrashPath string
	nativeStderrPath string
	restoreStderr    func()
	crashEnabled     bool
	sentinelOwned    bool
	sentinel         SessionSentinel
	keepReports      int
	appVersion       string
	buildCommit      string
	buildProfile     string
	dataMode         string
	reportSeq        atomic.Uint64
}

func (c *crashRuntimeState) setup(opts Options, activeLogPath string) *CrashReport {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.logsDir = strings.TrimSpace(opts.LogsDir)
	c.appVersion = strings.TrimSpace(opts.AppVersion)
	c.buildCommit = strings.TrimSpace(opts.BuildCommit)
	c.buildProfile = strings.TrimSpace(opts.BuildProfile)
	c.dataMode = strings.TrimSpace(opts.DataMode)
	c.keepReports = opts.KeepCrashReports
	if c.keepReports <= 0 {
		c.keepReports = defaultKeepCrashReports
	}
	if c.logsDir == "" {
		return nil
	}
	c.crashesDir = filepath.Join(c.logsDir, "crashes")
	_ = os.MkdirAll(c.crashesDir, 0o755)
	c.sentinelPath = filepath.Join(c.logsDir, SessionSentinelFileName)

	pid := os.Getpid()
	var prevCrash *CrashReport
	if opts.EnableSentinel {
		prevCrash = c.inspectPreviousSentinelLocked(pid, opts.SuppressSyntheticUncleanExit)
	}
	cleanupEmptyDeadCrashFiles(c.crashesDir, pid)

	stamp := time.Now().UTC().Format("20060102_150405")
	if opts.EnableCrashCapture {
		if strings.TrimSpace(os.Getenv("GOTRACEBACK")) == "" {
			debug.SetTraceback("all")
		}
		rtPath := filepath.Join(c.crashesDir, fmt.Sprintf("runtime_crash_%s_pid%d.log", stamp, pid))
		if f, err := os.OpenFile(rtPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			if serr := debug.SetCrashOutput(f, debug.CrashOptions{}); serr == nil {
				c.runtimeCrashPath = rtPath
				c.crashEnabled = true
			} else {
				_ = os.Remove(rtPath)
			}
			// SetCrashOutput 已在 runtime 内复制底层句柄，此处可安全关闭 Go *os.File
			_ = f.Close()
		}

		if p, restore, err := captureNativeStderrIfDetached(c.crashesDir, stamp, pid); err == nil {
			c.nativeStderrPath = p
			c.restoreStderr = restore
		}
	}

	if opts.EnableSentinel {
		createdAt, _ := processStartTime(pid)
		sent := SessionSentinel{
			Schema:           SessionSentinelSchema,
			SessionID:        fmt.Sprintf("%s_%d", stamp, pid),
			PID:              pid,
			ProcessCreatedAt: createdAt,
			StartedAt:        time.Now().UTC(),
			AppVersion:       c.appVersion,
			BuildCommit:      c.buildCommit,
			BuildProfile:     c.buildProfile,
			DataMode:         c.dataMode,
			ActiveLogPath:    activeLogPath,
			RuntimeCrashFile: c.runtimeCrashPath,
			NativeStderrFile: c.nativeStderrPath,
		}
		if raw, err := json.MarshalIndent(sent, "", "  "); err == nil {
			if writeFileAtomicSimple(c.sentinelPath, append(raw, '\n')) == nil {
				c.sentinelOwned = true
				c.sentinel = sent
			}
		}
	}

	_, _ = PruneCrashReports(c.crashesDir, c.keepReports)
	return prevCrash
}

func (c *crashRuntimeState) closeClean() {
	c.closeInternal(false, nil)
}

// closeAbnormal 用于主线程顶层 panic 或 App.Run 致命错误退出：
// 解除句柄并清理空崩溃占位文件，但保留并标注 session_active.json，保证下次启动必然向用户弹出崩溃提醒。
func (c *crashRuntimeState) closeAbnormal(rep *CrashReport) {
	c.closeInternal(true, rep)
}

func (c *crashRuntimeState) closeInternal(preserveSentinel bool, fatalRep *CrashReport) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.crashEnabled {
		// 必须先解除 Go runtime 复制的 crash FD，再删除空的崩溃文件（否则 Windows 上因句柄占用删除失败）
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		c.crashEnabled = false
	}
	if c.runtimeCrashPath != "" {
		if st, err := os.Stat(c.runtimeCrashPath); err == nil && st.Size() == 0 {
			_ = os.Remove(c.runtimeCrashPath)
		}
		c.runtimeCrashPath = ""
	}
	if c.restoreStderr != nil {
		c.restoreStderr()
		c.restoreStderr = nil
		c.nativeStderrPath = ""
	}
	if c.sentinelOwned && c.sentinelPath != "" {
		if preserveSentinel {
			sent := c.sentinel
			if sent.Schema == "" {
				sent.Schema = SessionSentinelSchema
				sent.PID = os.Getpid()
				sent.StartedAt = time.Now().UTC()
			}
			if fatalRep != nil && strings.TrimSpace(fatalRep.FilePath) != "" {
				sent.FatalReportFile = fatalRep.FilePath
			}
			if raw, err := json.MarshalIndent(sent, "", "  "); err == nil {
				_ = writeFileAtomicSimple(c.sentinelPath, append(raw, '\n'))
			}
		} else {
			// 仅删除归属当前会话的哨兵，避免误删新拉起实例的哨兵
			var cur SessionSentinel
			if raw, err := os.ReadFile(c.sentinelPath); err == nil && json.Unmarshal(raw, &cur) == nil {
				if cur.PID == os.Getpid() && (c.sentinel.SessionID == "" || cur.SessionID == c.sentinel.SessionID) {
					_ = os.Remove(c.sentinelPath)
				}
			}
		}
		c.sentinelOwned = false
	}
}

func isSentinelSessionStillLive(prev SessionSentinel, currentPID int) bool {
	// 已经显式记录了致命崩溃报告的哨兵，无条件视为异常终止
	if strings.TrimSpace(prev.FatalReportFile) != "" {
		return false
	}
	if prev.PID <= 0 {
		return false
	}
	alive := prev.PID == currentPID || processAlive(prev.PID)
	if !alive {
		return false
	}
	// 通过系统进程创建时间比对识破 PID 复用（含重启后同 PID 或本进程复用旧 PID）
	liveCreated, ok := processStartTime(prev.PID)
	if ok {
		const skew = 2 * time.Second
		if !prev.ProcessCreatedAt.IsZero() {
			diff := liveCreated.Sub(prev.ProcessCreatedAt)
			if diff < 0 {
				diff = -diff
			}
			return diff <= skew
		}
		if !prev.StartedAt.IsZero() {
			// 原进程必然早于（或约等于）它写入哨兵的时间；若当前存活进程创建于哨兵写入之后，说明原进程已死且 PID 被复用
			if liveCreated.After(prev.StartedAt.Add(skew)) {
				return false
			}
		}
	}
	return true
}

func (c *crashRuntimeState) inspectPreviousSentinelLocked(currentPID int, suppressSyntheticUnclean bool) *CrashReport {
	raw, err := os.ReadFile(c.sentinelPath)
	if err != nil {
		return nil
	}
	var prev SessionSentinel
	if err := json.Unmarshal(raw, &prev); err != nil || prev.Schema != SessionSentinelSchema {
		return nil
	}
	if prev.PID <= 0 {
		return nil
	}
	if isSentinelSessionStillLive(prev, currentPID) {
		return nil
	}
	// 上一进程已死（或已记录主线程致命异常）且未能执行干净退出
	_ = os.Remove(c.sentinelPath)

	// 0. 最优先检查上次主线程致命错误 / 顶层 panic 显式记录的崩溃报告
	if prev.FatalReportFile != "" {
		if st, serr := os.Stat(prev.FatalReportFile); serr == nil && st.Size() > 0 {
			rep := parseCrashReportFile(prev.FatalReportFile, st)
			if rep.AppVersion == "" {
				rep.AppVersion = prev.AppVersion
			}
			if rep.BuildCommit == "" {
				rep.BuildCommit = prev.BuildCommit
			}
			if rep.PID == 0 {
				rep.PID = prev.PID
			}
			return &rep
		}
	}

	// 1. 优先检查 Go runtime SetCrashOutput 是否落盘了完整崩溃堆栈
	if prev.RuntimeCrashFile != "" {
		if st, serr := os.Stat(prev.RuntimeCrashFile); serr == nil {
			if st.Size() > 0 {
				rep := parseCrashReportFile(prev.RuntimeCrashFile, st)
				if rep.AppVersion == "" {
					rep.AppVersion = prev.AppVersion
				}
				if rep.BuildCommit == "" {
					rep.BuildCommit = prev.BuildCommit
				}
				if rep.PID == 0 {
					rep.PID = prev.PID
				}
				return &rep
			}
			_ = os.Remove(prev.RuntimeCrashFile)
		}
	}

	// 2. 其次检查无控制台 Windows GUI 捕获到的原生 stderr 输出（如 Rust/C++/Direct2D fatal）
	if prev.NativeStderrFile != "" {
		if st, serr := os.Stat(prev.NativeStderrFile); serr == nil {
			if st.Size() > 0 {
				rep := parseCrashReportFile(prev.NativeStderrFile, st)
				if rep.AppVersion == "" {
					rep.AppVersion = prev.AppVersion
				}
				if rep.PID == 0 {
					rep.PID = prev.PID
				}
				return &rep
			}
			_ = os.Remove(prev.NativeStderrFile)
		}
	}

	// 3. 若进程被 OOM / 原生非 Go 线程崩溃 / 强杀而无堆栈落盘，合成一份带日志尾部的异常退出报告。
	// 开发态热重载（如 mygo dev 修改源码自动强杀重建）仅在“上次哨兵同样为 dev 构建”时跳过无堆栈合成误报，
	// 防止共用同一 --data-dir 目录时开发版误吞正式版的异常退出记录。
	if suppressSyntheticUnclean && strings.EqualFold(strings.TrimSpace(prev.BuildProfile), "dev") {
		return nil
	}
	tailLines := TailFileLines(prev.ActiveLogPath, 80)
	var body strings.Builder
	fmt.Fprintf(&body, "%s\n", CrashReportHeader)
	fmt.Fprintf(&body, "Schema: %s\n", CrashReportSchema)
	fmt.Fprintf(&body, "Kind: %s\n", CrashKindUncleanExit)
	fmt.Fprintf(&body, "Time: %s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&body, "PreviousStartedAt: %s\n", prev.StartedAt.UTC().Format(time.RFC3339))
	if prev.AppVersion != "" {
		verLine := prev.AppVersion
		if prev.BuildCommit != "" {
			verLine += " (" + prev.BuildCommit + ")"
		}
		fmt.Fprintf(&body, "AppVersion: %s\n", verLine)
	}
	if prev.BuildProfile != "" {
		fmt.Fprintf(&body, "BuildProfile: %s\n", prev.BuildProfile)
	}
	if prev.DataMode != "" {
		fmt.Fprintf(&body, "DataMode: %s\n", prev.DataMode)
	}
	fmt.Fprintf(&body, "OS/Arch: %s/%s | Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Fprintf(&body, "PID: %d\n", prev.PID)
	fmt.Fprintf(&body, "Component: runtime.sentinel\n")
	fmt.Fprintf(&body, "Summary: Previous AgentDeck session (PID %d) terminated unexpectedly without clean shutdown (possible native crash, OOM, power loss, or forced termination)\n", prev.PID)
	if len(tailLines) > 0 {
		body.WriteString("\n--- Tail of Previous Application Log ---\n")
		for _, ln := range tailLines {
			body.WriteString(RedactString(ln))
			body.WriteByte('\n')
		}
	}

	stamp := time.Now().UTC().Format("20060102_150405")
	f, _, outPath, cerr := createExclusiveCrashFile(c.crashesDir, string(CrashKindUncleanExit), stamp, prev.PID, &c.reportSeq)
	if cerr != nil {
		return nil
	}
	_, werr := f.Write([]byte(body.String()))
	_ = f.Sync()
	_ = f.Close()
	if werr != nil {
		_ = os.Remove(outPath)
		return nil
	}
	st, err := os.Stat(outPath)
	if err != nil {
		return nil
	}
	rep := parseCrashReportFile(outPath, st)
	return &rep
}

func (c *crashRuntimeState) writeReport(kind CrashKind, component, summary string, stack []byte, extra map[string]any, recentLogs []Entry) (CrashReport, error) {
	c.mu.Lock()
	crashesDir := c.crashesDir
	keep := c.keepReports
	appVer := c.appVersion
	commit := c.buildCommit
	profile := c.buildProfile
	dataMode := c.dataMode
	c.mu.Unlock()

	now := time.Now().UTC()
	pid := os.Getpid()
	safeSummary := RedactString(strings.TrimSpace(summary))
	if safeSummary == "" {
		safeSummary = string(kind)
	}
	comp := strings.TrimSpace(component)
	if comp == "" {
		comp = "app"
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", CrashReportHeader)
	fmt.Fprintf(&b, "Schema: %s\n", CrashReportSchema)
	fmt.Fprintf(&b, "Kind: %s\n", kind)
	fmt.Fprintf(&b, "Time: %s\n", now.Format(time.RFC3339Nano))
	if appVer != "" {
		ver := appVer
		if commit != "" {
			ver += " (" + commit + ")"
		}
		fmt.Fprintf(&b, "AppVersion: %s\n", ver)
	}
	if profile != "" {
		fmt.Fprintf(&b, "BuildProfile: %s\n", profile)
	}
	if dataMode != "" {
		fmt.Fprintf(&b, "DataMode: %s\n", dataMode)
	}
	fmt.Fprintf(&b, "OS/Arch: %s/%s | Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Fprintf(&b, "PID: %d | Goroutines: %d | HeapAlloc: %s | Sys: %s\n",
		pid, runtime.NumGoroutine(), formatBytesCompact(ms.HeapAlloc), formatBytesCompact(ms.Sys))
	fmt.Fprintf(&b, "Component: %s\n", comp)
	fmt.Fprintf(&b, "Summary: %s\n", safeSummary)

	if len(extra) > 0 {
		keys := make([]string, 0, len(extra))
		for k := range extra {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("\n--- Context ---\n")
		for _, k := range keys {
			var val string
			if IsSensitiveKey(k) {
				val = RedactedToken
			} else {
				val = RedactValue(extra[k])
			}
			fmt.Fprintf(&b, "%s: %s\n", k, val)
		}
	}

	if len(stack) > 0 {
		b.WriteString("\n--- Stack Trace ---\n")
		b.WriteString(RedactString(string(stack)))
		if stack[len(stack)-1] != '\n' {
			b.WriteByte('\n')
		}
	}

	if len(recentLogs) > 0 {
		fmt.Fprintf(&b, "\n--- Recent Application Logs (last %d) ---\n", len(recentLogs))
		for _, e := range recentLogs {
			b.WriteString(e.FormatLine(time.UTC))
			b.WriteByte('\n')
		}
	}

	rep := CrashReport{
		Kind:        kind,
		Component:   comp,
		Summary:     safeSummary,
		OccurredAt:  now,
		AppVersion:  appVer,
		BuildCommit: commit,
		PID:         pid,
	}

	if crashesDir == "" {
		rep.ID = fmt.Sprintf("%s_%s_pid%d", kind, now.Format("20060102_150405"), pid)
		return rep, nil
	}
	if err := os.MkdirAll(crashesDir, 0o755); err != nil {
		return rep, err
	}

	prefix := string(kind)
	if prefix == "" {
		prefix = "crash"
	}
	stamp := now.Format("20060102_150405")
	f, fileName, filePath, err := createExclusiveCrashFile(crashesDir, prefix, stamp, pid, &c.reportSeq)
	if err != nil {
		return rep, err
	}

	content := []byte(b.String())
	_, werr := f.Write(content)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil {
		return rep, werr
	}
	if serr != nil {
		return rep, serr
	}
	if cerr != nil {
		return rep, cerr
	}

	rep.ID = strings.TrimSuffix(fileName, filepath.Ext(fileName))
	rep.FileName = fileName
	rep.FilePath = filePath
	rep.SizeBytes = int64(len(content))

	if keep > 0 {
		_, _ = PruneCrashReports(crashesDir, keep)
	}
	return rep, nil
}

// ListCrashReports 枚举崩溃目录下的全部有效非空崩溃报告（按时间倒序排列）
func ListCrashReports(crashesDir string) ([]CrashReport, error) {
	dir := strings.TrimSpace(crashesDir)
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []CrashReport
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !isManagedCrashFileName(name) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.Size() == 0 {
			continue
		}
		out = append(out, parseCrashReportFile(filepath.Join(dir, name), info))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].OccurredAt.Equal(out[j].OccurredAt) {
			return out[i].OccurredAt.After(out[j].OccurredAt)
		}
		return out[i].FileName > out[j].FileName
	})
	return out, nil
}

// ReadCrashReport 读取并脱敏一份崩溃报告内容（超出上限时安全截断）
func ReadCrashReport(filePath string) (string, bool, error) {
	p := strings.TrimSpace(filePath)
	if p == "" {
		return "", false, fmt.Errorf("empty crash report path")
	}
	f, err := os.Open(p)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	buf := make([]byte, maxReadCrashBytes+1)
	n, rerr := f.Read(buf)
	if rerr != nil && n == 0 {
		return "", false, rerr
	}
	truncated := n > maxReadCrashBytes
	if truncated {
		n = maxReadCrashBytes
	}
	return RedactString(string(buf[:n])), truncated, nil
}

// DeleteCrashReport 安全删除指定崩溃报告文件（校验文件名归属，禁止越界删除）
func DeleteCrashReport(crashesDir, fileName string) error {
	dir := strings.TrimSpace(crashesDir)
	base := filepath.Base(strings.TrimSpace(fileName))
	if dir == "" || base == "" || base == "." || !isManagedCrashFileName(base) {
		return fmt.Errorf("invalid crash report name: %q", fileName)
	}
	return os.Remove(filepath.Join(dir, base))
}

// ClearCrashReports 清除历史崩溃报告（自动跳过当前进程正在占用的活跃句柄文件）
func ClearCrashReports(crashesDir string) (removed int, freedBytes int64) {
	reports, err := ListCrashReports(crashesDir)
	if err != nil {
		return 0, 0
	}
	for _, rep := range reports {
		if err := os.Remove(rep.FilePath); err == nil {
			removed++
			freedBytes += rep.SizeBytes
		}
	}
	return removed, freedBytes
}

// PruneCrashReports 将崩溃报告数量裁剪至 maxKeep 以内，清理最旧文件
func PruneCrashReports(crashesDir string, maxKeep int) (removed int, freedBytes int64) {
	if maxKeep <= 0 {
		maxKeep = defaultKeepCrashReports
	}
	reports, err := ListCrashReports(crashesDir)
	if err != nil || len(reports) <= maxKeep {
		return 0, 0
	}
	for _, rep := range reports[maxKeep:] {
		if err := os.Remove(rep.FilePath); err == nil {
			removed++
			freedBytes += rep.SizeBytes
		}
	}
	return removed, freedBytes
}

// IsManagedCrashFileName 判断文件名是否属于 AgentDeck 托管的崩溃报告格式
func IsManagedCrashFileName(name string) bool {
	return isManagedCrashFileName(name)
}

func isManagedCrashFileName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasSuffix(low, ".log") && !strings.HasSuffix(low, ".dmp") {
		return false
	}
	for _, pfx := range []string{
		"panic_", "crash_", "runtime_crash_", "unclean_exit_", "native_stderr_", "fatal_error_", "minidump_",
	} {
		if strings.HasPrefix(low, pfx) {
			return true
		}
	}
	return false
}

func cleanupEmptyDeadCrashFiles(crashesDir string, currentPID int) {
	entries, err := os.ReadDir(crashesDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "runtime_crash_") && !strings.HasPrefix(name, "native_stderr_") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.Size() > 0 {
			continue
		}
		pid := parsePIDFromCrashName(name)
		if pid > 0 && pid != currentPID && !processAlive(pid) {
			_ = os.Remove(filepath.Join(crashesDir, name))
		}
	}
}

func parsePIDFromCrashName(name string) int {
	low := strings.ToLower(name)
	idx := strings.LastIndex(low, "_pid")
	if idx < 0 {
		return 0
	}
	rest := low[idx+4:]
	if dot := strings.IndexByte(rest, '.'); dot >= 0 {
		rest = rest[:dot]
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func parseCrashReportFile(path string, info os.FileInfo) CrashReport {
	name := filepath.Base(path)
	rep := CrashReport{
		ID:         strings.TrimSuffix(name, filepath.Ext(name)),
		FileName:   name,
		FilePath:   path,
		Kind:       inferCrashKind(name),
		OccurredAt: info.ModTime().UTC(),
		SizeBytes:  info.Size(),
		PID:        parsePIDFromCrashName(name),
	}
	f, err := os.Open(path)
	if err != nil {
		return rep
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 8192), 64*1024)
	linesRead := 0
	var firstNonEmpty string
	for sc.Scan() && linesRead < 28 {
		linesRead++
		ln := strings.TrimSpace(sc.Text())
		if ln == "" {
			continue
		}
		if firstNonEmpty == "" && ln != CrashReportHeader {
			firstNonEmpty = ln
		}
		switch {
		case strings.HasPrefix(ln, "Kind: "):
			rep.Kind = CrashKind(strings.TrimSpace(strings.TrimPrefix(ln, "Kind: ")))
		case strings.HasPrefix(ln, "Time: "):
			if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(strings.TrimPrefix(ln, "Time: "))); perr == nil {
				rep.OccurredAt = t
			}
		case strings.HasPrefix(ln, "Component: "):
			rep.Component = strings.TrimSpace(strings.TrimPrefix(ln, "Component: "))
		case strings.HasPrefix(ln, "Summary: "):
			rep.Summary = RedactString(strings.TrimSpace(strings.TrimPrefix(ln, "Summary: ")))
		case strings.HasPrefix(ln, "AppVersion: "):
			rawVer := strings.TrimSpace(strings.TrimPrefix(ln, "AppVersion: "))
			if idx := strings.Index(rawVer, " ("); idx > 0 && strings.HasSuffix(rawVer, ")") {
				rep.AppVersion = strings.TrimSpace(rawVer[:idx])
				rep.BuildCommit = strings.TrimSpace(rawVer[idx+2 : len(rawVer)-1])
			} else {
				rep.AppVersion = rawVer
			}
		case strings.HasPrefix(ln, "PID: "):
			rest := strings.TrimSpace(strings.TrimPrefix(ln, "PID: "))
			if pipe := strings.IndexByte(rest, '|'); pipe > 0 {
				rest = strings.TrimSpace(rest[:pipe])
			}
			if n, nerr := strconv.Atoi(rest); nerr == nil && n > 0 {
				rep.PID = n
			}
		}
	}
	if rep.Summary == "" && firstNonEmpty != "" {
		rep.Summary = RedactString(firstNonEmpty)
	}
	if len(rep.Summary) > 220 {
		rep.Summary = rep.Summary[:217] + "..."
	}
	return rep
}

func inferCrashKind(fileName string) CrashKind {
	low := strings.ToLower(fileName)
	switch {
	case strings.HasPrefix(low, "runtime_crash_"):
		return CrashKindRuntime
	case strings.HasPrefix(low, "native_stderr_"):
		return CrashKindNativeStderr
	case strings.HasPrefix(low, "unclean_exit_"):
		return CrashKindUncleanExit
	case strings.HasPrefix(low, "fatal_error_"):
		return CrashKindFatalError
	default:
		return CrashKindPanic
	}
}

// TailFileLines 读取文本文件最后 maxLines 行（有界读取尾部 128KB，绝不把超大文件全量读入内存）
func TailFileLines(path string, maxLines int) []string {
	if strings.TrimSpace(path) == "" || maxLines <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return nil
	}
	const tailWindow = 128 * 1024
	offset := int64(0)
	if st.Size() > tailWindow {
		offset = st.Size() - tailWindow
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, tailWindow+1024))
	if err != nil && len(raw) == 0 {
		return nil
	}
	if offset > 0 {
		// 丢弃可能截断的首行残片
		if nl := strings.IndexByte(string(raw), '\n'); nl >= 0 && nl+1 < len(raw) {
			raw = raw[nl+1:]
		}
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	out := make([]string, 0, min(len(lines), maxLines))
	for _, ln := range lines {
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	if len(out) > maxLines {
		out = out[len(out)-maxLines:]
	}
	return out
}

// createExclusiveCrashFile 使用 O_CREATE|O_EXCL 原子排他创建唯一崩溃报告文件，杜绝高并发崩溃互相覆盖截断
func createExclusiveCrashFile(crashesDir, prefix, stamp string, pid int, seqCounter *atomic.Uint64) (*os.File, string, string, error) {
	if err := os.MkdirAll(crashesDir, 0o755); err != nil {
		return nil, "", "", err
	}
	baseName := fmt.Sprintf("%s_%s_pid%d.log", prefix, stamp, pid)
	basePath := filepath.Join(crashesDir, baseName)
	if f, err := os.OpenFile(basePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600); err == nil {
		return f, baseName, basePath, nil
	} else if !errors.Is(err, os.ErrExist) {
		return nil, "", "", err
	}
	for attempt := 0; attempt < 10000; attempt++ {
		var seq uint64
		if seqCounter != nil {
			seq = seqCounter.Add(1)
		} else {
			seq = uint64(attempt + 1)
		}
		fileName := fmt.Sprintf("%s_%s_%04d_pid%d.log", prefix, stamp, seq, pid)
		filePath := filepath.Join(crashesDir, fileName)
		f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err == nil {
			return f, fileName, filePath, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", "", err
		}
	}
	return nil, "", "", fmt.Errorf("applog: exhausted unique crash report filename attempts in %s", crashesDir)
}

func writeFileAtomicSimple(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + fmt.Sprintf(".tmp_%d", os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(path, data, 0o600)
	}
	return nil
}

func formatBytesCompact(n uint64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
