package applog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Level 定义统一的应用日志级别（支持动态热切换）
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

// ParseLevel 解析字符串为规范化日志级别（无效值回退 LevelInfo）
func ParseLevel(raw string) Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug", "trace":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error", "err", "fatal":
		return LevelError
	default:
		return LevelInfo
	}
}

// String 返回小写标准日志级别名称
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

func (l Level) toSlog() slog.Level {
	switch l {
	case LevelDebug:
		return slog.LevelDebug
	case LevelWarn:
		return slog.LevelWarn
	case LevelError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func levelFromSlog(l slog.Level) Level {
	switch {
	case l <= slog.LevelDebug:
		return LevelDebug
	case l < slog.LevelWarn:
		return LevelInfo
	case l < slog.LevelError:
		return LevelWarn
	default:
		return LevelError
	}
}

// Options 控制全局日志与崩溃捕获底座的初始化参数
type Options struct {
	LogsDir            string // 留空则仅写入内存环形缓冲（适用于 --demo 与内存单测）
	FileName           string // 默认 "app.jsonl"
	ArchivePrefix      string // 可选：归档保留配额共享前缀（如多实例 mcp_serve_pid*.jsonl 共用 "mcp_serve_"）
	Level              Level
	MaxSizeMB          int  // 默认 10 MB
	MaxFiles           int  // 默认 10 份归档
	MaxAgeDays         int  // 默认 14 天
	Compress           bool // 轮转归档 gzip 压缩
	KeepCrashReports   int  // 最多保留崩溃报告数，默认 30
	MirrorStderr       bool // 开发态或 CLI 同步输出可读单行到 stderr
	EnableCrashCapture           bool // 启用 debug.SetCrashOutput + Windows 无控制台 stderr 捕获
	EnableSentinel               bool // 启用 session_active.json 上次异常退出检测
	SuppressSyntheticUncleanExit bool // 开发态热重载强杀重启时，仅当上一哨兵同为 dev 构建时跳过无堆栈合成 unclean_exit 误报（同目录正式版异常与真实 panic/runtime/native 崩溃仍完整上报）
	BridgeStdLog                 bool // 将标准库 log.Printf / slog.Default 接入统一脱敏管线
	RingCapacity       int  // 内存环形缓冲容量，默认 2000
	AppVersion         string
	BuildCommit        string
	BuildProfile       string
	DataMode           string
	OnPanic            func(CrashReport)
}

// Stats 汇总日志系统实时运行指标与磁盘占用
type Stats struct {
	Initialized     bool
	LogsDir         string
	CrashesDir      string
	ActiveLogPath   string
	Level           Level
	BufferedEntries int
	TotalLogged     uint64
	WarnCount       uint64
	ErrorCount      uint64
	ActiveLogBytes  int64
	ArchiveCount    int
	ArchiveBytes    int64
	CrashCount      int
	CrashBytes      int64
	TotalDiskBytes  int64
	Rotations       uint64
	WriteErrors     uint64
	LastWriteError  string
	CrashCaptureOn  bool
}

type system struct {
	mu              sync.RWMutex
	initialized     bool
	diskInitFailed  bool
	initErr         string
	opts            Options
	levelVar        *slog.LevelVar
	ring            *RingBuffer
	rotator         *RotatingWriter
	crash           crashRuntimeState
	prevUnclean     *CrashReport
	onPanic         func(CrashReport)
	stderrWriter    io.Writer
	stderrMu        sync.Mutex
	baseHandler     *fanoutHandler
	defaultLogger   *slog.Logger
	compLoggers     sync.Map // map[string]*slog.Logger（每次 Init/Close 创建新 system 自动重置）
	prevSlogDefault *slog.Logger
	prevStdOut      io.Writer
	prevStdFlags    int
	bridgedStdLog   bool
	pid             int
}

var (
	lifecycleMu sync.Mutex
	activeSys   atomic.Pointer[system]
)

func init() {
	activeSys.Store(newDefaultMemorySystem())
}

func currentSys() *system {
	if s := activeSys.Load(); s != nil {
		return s
	}
	fallback := newDefaultMemorySystem()
	activeSys.Store(fallback)
	return fallback
}

func newDefaultMemorySystem() *system {
	lv := &slog.LevelVar{}
	lv.Set(slog.LevelInfo)
	s := &system{
		levelVar:     lv,
		ring:         NewRingBuffer(DefaultRingCapacity),
		stderrWriter: os.Stderr,
		pid:          os.Getpid(),
	}
	s.baseHandler = &fanoutHandler{sys: s}
	s.defaultLogger = slog.New(s.baseHandler)
	return s
}

func (s *system) shutdown(abnormal bool, fatalRep *CrashReport) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.initialized {
		s.mu.Unlock()
		return nil
	}
	rot := s.rotator
	s.rotator = nil
	s.initialized = false
	bridged := s.bridgedStdLog
	prevSlog := s.prevSlogDefault
	prevOut := s.prevStdOut
	prevFlags := s.prevStdFlags
	s.bridgedStdLog = false
	s.prevSlogDefault = nil
	s.mu.Unlock()

	if bridged {
		// 必须先恢复 slog.Default 再恢复 log.SetOutput，避免 slog.SetDefault 覆盖已恢复的 log 输出目标
		if prevSlog != nil {
			slog.SetDefault(prevSlog)
		}
		if prevOut != nil {
			log.SetOutput(prevOut)
			log.SetFlags(prevFlags)
		}
	}
	var closeErr error
	if rot != nil {
		closeErr = rot.Close()
	}
	if abnormal {
		s.crash.closeAbnormal(fatalRep)
	} else {
		s.crash.closeClean()
	}
	return closeErr
}

// Init 初始化全局结构化日志与崩溃捕获底座；若检测到上一次进程异常退出，返回对应的崩溃报告摘要。
func Init(opts Options) (*CrashReport, error) {
	if opts.RingCapacity <= 0 {
		opts.RingCapacity = DefaultRingCapacity
	}
	if opts.KeepCrashReports <= 0 {
		opts.KeepCrashReports = defaultKeepCrashReports
	}
	if strings.TrimSpace(opts.FileName) == "" {
		opts.FileName = "app.jsonl"
	}

	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()

	// 若之前已初始化，先干净收尾避免文件句柄泄漏
	if old := activeSys.Load(); old != nil {
		_ = old.shutdown(false, nil)
	}

	lv := &slog.LevelVar{}
	lv.Set(opts.Level.toSlog())

	s := &system{
		initialized:  true,
		opts:         opts,
		levelVar:     lv,
		ring:         NewRingBuffer(opts.RingCapacity),
		onPanic:      opts.OnPanic,
		stderrWriter: os.Stderr,
		pid:          os.Getpid(),
	}

	var initErr error
	activePath := ""
	if strings.TrimSpace(opts.LogsDir) != "" {
		rot, err := NewRotatingWriter(RotatorConfig{
			Dir:           opts.LogsDir,
			FileName:      opts.FileName,
			ArchivePrefix: opts.ArchivePrefix,
			MaxSizeMB:     opts.MaxSizeMB,
			MaxFiles:      opts.MaxFiles,
			MaxAgeDays:    opts.MaxAgeDays,
			Compress:      opts.Compress,
		})
		if err != nil {
			initErr = err
			s.diskInitFailed = true
			s.initErr = err.Error()
		} else {
			s.rotator = rot
			activePath = rot.ActivePath()
		}
	}

	s.prevUnclean = s.crash.setup(opts, activePath)
	s.baseHandler = &fanoutHandler{sys: s}
	s.defaultLogger = slog.New(s.baseHandler)

	if opts.BridgeStdLog {
		s.prevSlogDefault = slog.Default()
		s.prevStdOut = log.Writer()
		s.prevStdFlags = log.Flags()
		s.bridgedStdLog = true
		// 必须先安装 slog.SetDefault 再调用 log.SetOutput：Go 标准库 slog.SetDefault 会重置 log.Default() 的输出器为固定 INFO 桥接器
		slog.SetDefault(s.defaultLogger)
		log.SetFlags(0)
		log.SetOutput(&stdLogBridge{logger: slog.New(s.baseHandler.withComponent("stdlib")), sys: s})
	}

	activeSys.Store(s)

	if initErr != nil {
		L("applog").Error("failed to initialize disk log writer", "logs_dir", opts.LogsDir, "file", opts.FileName, "error", initErr)
	}

	if s.prevUnclean != nil {
		L("crash").Warn("detected previous unclean exit or crash report",
			"kind", string(s.prevUnclean.Kind),
			"report_file", s.prevUnclean.FileName,
			"summary", s.prevUnclean.Summary,
		)
	}
	return s.prevUnclean, initErr
}

// Configure 在运行期动态热更新日志级别、轮转保留参数与崩溃留存上限（零重启生效）
func Configure(level Level, maxSizeMB, maxFiles, maxAgeDays int, compress bool, keepCrashReports int) {
	s := currentSys()
	s.mu.Lock()
	if s.levelVar != nil {
		s.levelVar.Set(level.toSlog())
	}
	s.opts.Level = level
	s.opts.MaxSizeMB = maxSizeMB
	s.opts.MaxFiles = maxFiles
	s.opts.MaxAgeDays = maxAgeDays
	s.opts.Compress = compress
	if keepCrashReports > 0 {
		s.opts.KeepCrashReports = keepCrashReports
		s.crash.mu.Lock()
		s.crash.keepReports = keepCrashReports
		s.crash.mu.Unlock()
	}
	rot := s.rotator
	crashesDir := s.crash.crashesDir
	s.mu.Unlock()

	if rot != nil {
		rot.UpdatePolicy(maxSizeMB, maxFiles, maxAgeDays, compress)
	}
	if crashesDir != "" && keepCrashReports > 0 {
		_, _ = PruneCrashReports(crashesDir, keepCrashReports)
	}
}

// SetLevel 动态切换全局日志输出级别
func SetLevel(level Level) {
	s := currentSys()
	s.mu.Lock()
	if s.levelVar != nil {
		s.levelVar.Set(level.toSlog())
	}
	s.opts.Level = level
	s.mu.Unlock()
}

// CurrentLevel 返回当前生效的全局日志级别
func CurrentLevel() Level {
	s := currentSys()
	s.mu.RLock()
	lv := s.levelVar
	s.mu.RUnlock()
	if lv == nil {
		return LevelInfo
	}
	return levelFromSlog(lv.Level())
}

// SetPanicCallback 动态注册或替换恢复 panic 后的通知回调（例如推送 UI 提醒）
func SetPanicCallback(fn func(CrashReport)) {
	s := currentSys()
	s.mu.Lock()
	s.onPanic = fn
	s.mu.Unlock()
}

// Default 返回根结构化日志器
func Default() *slog.Logger {
	s := currentSys()
	s.mu.RLock()
	l := s.defaultLogger
	s.mu.RUnlock()
	if l == nil {
		return slog.Default()
	}
	return l
}

// L 返回绑定指定模块/组件标识的子日志器（如 applog.L("shell") / applog.L("storage.pebble")）
func L(component string) *slog.Logger {
	comp := strings.TrimSpace(component)
	if comp == "" {
		return Default()
	}
	s := currentSys()
	if cached, ok := s.compLoggers.Load(comp); ok {
		return cached.(*slog.Logger)
	}
	s.mu.RLock()
	bh := s.baseHandler
	s.mu.RUnlock()
	if bh == nil {
		return slog.Default().With("comp", comp)
	}
	l := slog.New(bh.withComponent(comp))
	actual, _ := s.compLoggers.LoadOrStore(comp, l)
	return actual.(*slog.Logger)
}

// Sync 强制将缓冲日志刷盘并 fsync
func Sync() error {
	s := currentSys()
	s.mu.RLock()
	rot := s.rotator
	s.mu.RUnlock()
	if rot == nil {
		return nil
	}
	return rot.Sync()
}

// Close 优雅关闭日志系统：刷盘、释放文件句柄、解除 SetCrashOutput 并在无崩溃时清理哨兵与空崩溃文件
func Close() error {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	s := activeSys.Load()
	if s == nil {
		return nil
	}
	err := s.shutdown(false, nil)
	activeSys.Store(newDefaultMemorySystem())
	return err
}

// CloseAbnormal 用于主线程顶层 panic 或致命启动失败退出：刷盘并安全释放句柄，但保留崩溃哨兵以供下次启动提醒用户
func CloseAbnormal(rep *CrashReport) error {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	s := activeSys.Load()
	if s == nil {
		return nil
	}
	err := s.shutdown(true, rep)
	activeSys.Store(newDefaultMemorySystem())
	return err
}

// InitError 返回磁盘日志初始化阶段的失败详情（无失败则返回空字符串）
func InitError() string {
	s := currentSys()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.initErr
}

// Recent 从进程内环形缓冲按过滤条件查询最近脱敏日志
func Recent(filter EntryFilter) []Entry {
	s := currentSys()
	s.mu.RLock()
	ring := s.ring
	s.mu.RUnlock()
	return ring.Snapshot(filter)
}

// ClearRing 清空进程内日志视图缓冲（保留磁盘日志文件）
func ClearRing() {
	s := currentSys()
	s.mu.RLock()
	ring := s.ring
	s.mu.RUnlock()
	ring.Clear()
}

// Subscribe 订阅新日志到达事件，返回取消订阅函数
func Subscribe(fn func()) func() {
	s := currentSys()
	s.mu.RLock()
	ring := s.ring
	s.mu.RUnlock()
	return ring.Subscribe(fn)
}

// PreviousUncleanCrash 返回本次启动时检测到的上次非正常退出/崩溃报告（无则为 nil）
func PreviousUncleanCrash() *CrashReport {
	s := currentSys()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.prevUnclean == nil {
		return nil
	}
	cp := *s.prevUnclean
	return &cp
}

// LogsDir 返回当前日志根目录路径
func LogsDir() string {
	s := currentSys()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.opts.LogsDir
}

// CrashesDir 返回当前崩溃报告子目录路径
func CrashesDir() string {
	s := currentSys()
	s.crash.mu.Lock()
	defer s.crash.mu.Unlock()
	return s.crash.crashesDir
}

// ActiveLogPath 返回当前活跃 JSONL 日志文件路径
func ActiveLogPath() string {
	s := currentSys()
	s.mu.RLock()
	rot := s.rotator
	s.mu.RUnlock()
	if rot == nil {
		return ""
	}
	return rot.ActivePath()
}

// ClearOldArchives 清除除当前活跃文件外的全部历史轮转归档日志
func ClearOldArchives() (removed int, freedBytes int64) {
	s := currentSys()
	s.mu.RLock()
	rot := s.rotator
	s.mu.RUnlock()
	if rot == nil {
		return 0, 0
	}
	return rot.ClearArchives()
}

// LiveMemoryStats 返回纯内存实时日志运行指标（零磁盘 I/O、零轮转锁阻塞，专供 60/120fps UI 帧渲染调用）
func LiveMemoryStats() Stats {
	s := currentSys()
	s.mu.RLock()
	initd := s.initialized
	diskFailed := s.diskInitFailed
	initErr := s.initErr
	logsDir := s.opts.LogsDir
	ring := s.ring
	rot := s.rotator
	lv := s.levelVar
	s.mu.RUnlock()

	s.crash.mu.Lock()
	crashesDir := s.crash.crashesDir
	crashOn := s.crash.crashEnabled
	s.crash.mu.Unlock()

	st := Stats{
		Initialized:    initd && !diskFailed,
		LogsDir:        logsDir,
		CrashesDir:     crashesDir,
		Level:          LevelInfo,
		CrashCaptureOn: crashOn,
	}
	if lv != nil {
		st.Level = levelFromSlog(lv.Level())
	}
	if ring != nil {
		st.BufferedEntries, st.TotalLogged, st.WarnCount, st.ErrorCount = ring.Counts()
	}
	if rot != nil {
		st.ActiveLogPath = rot.ActivePath()
		st.ActiveLogBytes, st.Rotations, st.WriteErrors, st.LastWriteError = rot.MemoryStats()
	}
	if diskFailed {
		st.WriteErrors++
		if st.LastWriteError == "" {
			st.LastWriteError = initErr
		}
	}
	return st
}

// ActiveStats 汇总实时日志与崩溃目录指标（含磁盘扫描，仅在后台异步或诊断导出时调用）
func ActiveStats() Stats {
	s := currentSys()
	s.mu.RLock()
	initd := s.initialized
	diskFailed := s.diskInitFailed
	initErr := s.initErr
	logsDir := s.opts.LogsDir
	ring := s.ring
	rot := s.rotator
	lv := s.levelVar
	s.mu.RUnlock()

	s.crash.mu.Lock()
	crashesDir := s.crash.crashesDir
	crashOn := s.crash.crashEnabled
	s.crash.mu.Unlock()

	st := Stats{
		Initialized:    initd && !diskFailed,
		LogsDir:        logsDir,
		CrashesDir:     crashesDir,
		Level:          LevelInfo,
		CrashCaptureOn: crashOn,
	}
	if lv != nil {
		st.Level = levelFromSlog(lv.Level())
	}
	if ring != nil {
		st.BufferedEntries, st.TotalLogged, st.WarnCount, st.ErrorCount = ring.Counts()
	}
	if rot != nil {
		st.ActiveLogPath = rot.ActivePath()
		st.ActiveLogBytes, st.ArchiveCount, st.ArchiveBytes, st.Rotations, st.WriteErrors, st.LastWriteError = rot.DiskStats()
	}
	if diskFailed {
		st.WriteErrors++
		if st.LastWriteError == "" {
			st.LastWriteError = initErr
		}
	}
	if crashesDir != "" {
		if reports, err := ListCrashReports(crashesDir); err == nil {
			st.CrashCount = len(reports)
			for _, r := range reports {
				st.CrashBytes += r.SizeBytes
			}
		}
	}
	st.TotalDiskBytes = st.ActiveLogBytes + st.ArchiveBytes + st.CrashBytes
	return st
}

// Recover 供直接 defer applog.Recover("comp", "scope", cb) 使用，捕获 panic、落盘崩溃报告并立即刷盘日志
func Recover(component, scope string, onRecovered func(CrashReport)) {
	if r := recover(); r != nil {
		rep := ReportRecoveredPanic(component, scope, r, nil)
		if onRecovered != nil {
			onRecovered(rep)
		}
	}
}

// ReportRecoveredPanic 记录已通过 recover() 捕获的 panic，写入完整堆栈崩溃报告并强制刷盘日志
func ReportRecoveredPanic(component, scope string, recovered any, extra map[string]any) CrashReport {
	return ReportRecoveredPanicWithStack(component, scope, recovered, debug.Stack(), extra)
}

// ReportRecoveredPanicWithStack 记录携带显式堆栈字节的 panic 崩溃报告（适合 uistore 等跨包钩子转发）
func ReportRecoveredPanicWithStack(component, scope string, recovered any, stack []byte, extra map[string]any) CrashReport {
	summary := fmt.Sprintf("panic in %s: %v", scope, recovered)
	if len(stack) == 0 {
		stack = debug.Stack()
	}
	ctxExtra := map[string]any{"scope": scope}
	for k, v := range extra {
		ctxExtra[k] = v
	}

	L(component).Error("recovered panic",
		"scope", scope,
		"panic", RedactString(fmt.Sprint(recovered)),
		"stack", RedactString(firstStackLines(stack, 14)),
	)
	_ = Sync()

	s := currentSys()
	s.mu.RLock()
	ring := s.ring
	cb := s.onPanic
	s.mu.RUnlock()

	var tail []Entry
	if ring != nil {
		tail = ring.Tail(40)
	}
	rep, _ := s.crash.writeReport(CrashKindPanic, component, summary, stack, ctxExtra, tail)
	if cb != nil {
		cb(rep)
	}
	return rep
}

// RecordFatalError 记录不可恢复的致命启动/运行错误并生成独立崩溃报告，同时立即同步刷盘
func RecordFatalError(component, scope string, err error, extra map[string]any) CrashReport {
	msg := "fatal error"
	if err != nil {
		msg = err.Error()
	}
	L(component).Error("fatal error", "scope", scope, "error", msg)
	_ = Sync()

	s := currentSys()
	s.mu.RLock()
	ring := s.ring
	s.mu.RUnlock()

	var tail []Entry
	if ring != nil {
		tail = ring.Tail(40)
	}
	rep, _ := s.crash.writeReport(CrashKindFatalError, component, fmt.Sprintf("%s: %s", scope, msg), debug.Stack(), extra, tail)
	return rep
}

// Go 启动自带 panic 恢复与崩溃落盘保护的后台 goroutine，杜绝后台异常无声带崩整个桌面应用
func Go(component, taskName string, fn func()) {
	if fn == nil {
		return
	}
	go func() {
		defer Recover(component, taskName, nil)
		fn()
	}()
}

// --- slog.Handler 多路分发与脱敏实现 ---

type fanoutHandler struct {
	sys       *system
	component string
	groups    []string
	attrs     []slog.Attr
}

func (h *fanoutHandler) withComponent(comp string) *fanoutHandler {
	cp := *h
	cp.component = comp
	cp.attrs = append([]slog.Attr(nil), h.attrs...)
	cp.groups = append([]string(nil), h.groups...)
	return &cp
}

func (h *fanoutHandler) Enabled(_ context.Context, lvl slog.Level) bool {
	if h == nil || h.sys == nil || h.sys.levelVar == nil {
		return lvl >= slog.LevelInfo
	}
	return lvl >= h.sys.levelVar.Level()
}

func (h *fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cp := *h
	cp.groups = append([]string(nil), h.groups...)
	cp.attrs = make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	cp.attrs = append(cp.attrs, h.attrs...)
	for _, a := range attrs {
		if a.Key == "comp" && len(h.groups) == 0 && a.Value.Kind() == slog.KindString {
			cp.component = strings.TrimSpace(a.Value.String())
			continue
		}
		cp.attrs = append(cp.attrs, a)
	}
	return &cp
}

func (h *fanoutHandler) WithGroup(name string) slog.Handler {
	if strings.TrimSpace(name) == "" {
		return h
	}
	cp := *h
	cp.attrs = append([]slog.Attr(nil), h.attrs...)
	cp.groups = append(append([]string(nil), h.groups...), name)
	return &cp
}

func (h *fanoutHandler) Handle(_ context.Context, r slog.Record) error {
	if h == nil || h.sys == nil {
		return nil
	}
	ts := r.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	lvl := levelFromSlog(r.Level)
	comp := h.component
	msg := RedactString(r.Message)

	flatAttrs := make(map[string]string)
	addAttr := func(prefix string, a slog.Attr) {
		ra := RedactAttr(a)
		if ra.Key == "" && ra.Value.Kind() != slog.KindGroup {
			return
		}
		if ra.Key == "comp" && prefix == "" && ra.Value.Kind() == slog.KindString {
			if c := strings.TrimSpace(ra.Value.String()); c != "" {
				comp = c
			}
			return
		}
		flattenAttr(flatAttrs, prefix, ra)
	}

	groupPrefix := strings.Join(h.groups, ".")
	for _, a := range h.attrs {
		addAttr("", a)
	}
	r.Attrs(func(a slog.Attr) bool {
		addAttr(groupPrefix, a)
		return true
	})

	source := ""
	if r.PC != 0 && (lvl >= LevelWarn || lvl == LevelDebug) {
		if f, _ := runtime.CallersFrames([]uintptr{r.PC}).Next(); f.File != "" {
			source = fmt.Sprintf("%s:%d", shortSourcePath(f.File), f.Line)
		}
	}

	entry := Entry{
		Time:      ts.UTC(),
		Level:     lvl,
		Component: comp,
		Message:   msg,
		Source:    source,
	}
	if len(flatAttrs) > 0 {
		entry.Attrs = flatAttrs
	}

	h.sys.mu.RLock()
	ring := h.sys.ring
	rot := h.sys.rotator
	mirror := h.sys.opts.MirrorStderr
	stderrW := h.sys.stderrWriter
	pid := h.sys.pid
	h.sys.mu.RUnlock()

	if ring != nil {
		entry.Seq = ring.Push(entry)
	}

	if rot != nil {
		rec := jsonLogRecord{
			App:       "agent_deck",
			Timestamp: entry.Time.Format(time.RFC3339Nano),
			Level:     strings.ToUpper(entry.Level.String()),
			Component: entry.Component,
			PID:       pid,
			Message:   entry.Message,
			Source:    entry.Source,
			Attrs:     entry.Attrs,
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rec); err == nil {
			// Warn 立即刷新到 OS 页缓存（免 NTFS FlushFileBuffers 阻塞），Error 及以上强制 fsync
			_ = rot.writeRecord(buf.Bytes(), lvl >= LevelWarn, lvl >= LevelError)
		}
	}

	if mirror && stderrW != nil {
		line := entry.FormatLine(time.Local) + "\n"
		h.sys.stderrMu.Lock()
		_, _ = io.WriteString(stderrW, line)
		h.sys.stderrMu.Unlock()
	}
	return nil
}

type jsonLogRecord struct {
	App       string            `json:"app"`
	Timestamp string            `json:"ts"`
	Level     string            `json:"level"`
	Component string            `json:"comp,omitempty"`
	PID       int               `json:"pid"`
	Message   string            `json:"msg"`
	Source    string            `json:"src,omitempty"`
	Attrs     map[string]string `json:"attrs,omitempty"`
}

func flattenAttr(dst map[string]string, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	key := a.Key
	if prefix != "" {
		if key != "" {
			key = prefix + "." + key
		} else {
			key = prefix
		}
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, sub := range a.Value.Group() {
			flattenAttr(dst, key, sub)
		}
		return
	}
	if key == "" {
		return
	}
	switch a.Value.Kind() {
	case slog.KindString:
		dst[key] = a.Value.String()
	case slog.KindTime:
		dst[key] = a.Value.Time().UTC().Format(time.RFC3339)
	case slog.KindDuration:
		dst[key] = a.Value.Duration().String()
	default:
		if v := a.Value.Any(); v != nil {
			dst[key] = fmt.Sprint(v)
		}
	}
}

func shortSourcePath(full string) string {
	norm := filepath.ToSlash(full)
	if idx := strings.LastIndex(norm, "/internal/"); idx >= 0 {
		return norm[idx+1:]
	}
	parts := strings.Split(norm, "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return filepath.Base(full)
}

func firstStackLines(stack []byte, maxLines int) string {
	lines := strings.Split(strings.TrimSpace(string(stack)), "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, " | ")
}

// stdLogBridge 将标准库 log.Printf / log.Fatal / http.Server.ErrorLog 自动转发到统一结构化脱敏日志管线
type stdLogBridge struct {
	logger *slog.Logger
	sys    *system
}

func isStdLogFatalOrPanicCaller() bool {
	var pcs [8]uintptr
	n := runtime.Callers(3, pcs[:])
	if n == 0 {
		return false
	}
	frames := runtime.CallersFrames(pcs[:n])
	for {
		fr, more := frames.Next()
		fn := fr.Function
		if strings.HasPrefix(fn, "log.") {
			if strings.Contains(fn, "Fatal") || strings.Contains(fn, "Panic") {
				return true
			}
		}
		if !more {
			break
		}
	}
	return false
}

func (b *stdLogBridge) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg == "" || b == nil || b.logger == nil {
		return len(p), nil
	}
	fatalCaller := isStdLogFatalOrPanicCaller()
	low := strings.ToLower(msg)
	switch {
	case fatalCaller || strings.Contains(low, "error") || strings.Contains(low, "fail") || strings.Contains(low, "panic") || strings.Contains(low, "fatal"):
		b.logger.Error(msg)
		if fatalCaller && b.sys != nil {
			b.sys.mu.RLock()
			rot := b.sys.rotator
			b.sys.mu.RUnlock()
			if rot != nil {
				_ = rot.Sync()
			}
		}
	case strings.Contains(low, "warn"):
		b.logger.Warn(msg)
	default:
		b.logger.Info(msg)
	}
	return len(p), nil
}
