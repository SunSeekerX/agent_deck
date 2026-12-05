package termemu

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image/color"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"agent_deck/internal/kit/i18n"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// CellColor 统一表达单元格前景色或背景色（Default=true 表示沿用终端主题默认色）
type CellColor struct {
	Default bool
	Indexed bool
	Index   uint8
	R, G, B uint8
}

// SnapshotCell 描述渲染快照中的单个单元格
type SnapshotCell struct {
	Text      string
	Width     int
	Fg        CellColor
	Bg        CellColor
	Bold      bool
	Faint     bool
	Italic    bool
	Underline bool
	Strike    bool
	Reverse   bool
	LinkURL   string
}

// SnapshotLine 描述渲染快照中的一行及其时间戳与增量缓存哈希
type SnapshotLine struct {
	AbsIndex  int
	Timestamp int64
	Hash      uint64
	Cells     []SnapshotCell
}

// FrameSnapshot 是供 MyGo 主线程无锁绘制的不可变终端帧快照
type FrameSnapshot struct {
	Revision      uint64
	Cols          int
	Rows          int
	ScrollbackLen int
	ScrollOffset  int
	AltScreen     bool
	CursorX       int
	CursorY       int
	CursorVisible bool
	CursorStyle   vt.CursorStyle
	CursorBlink   bool
	Title         string
	CWD           string
	Lines         []SnapshotLine
}

// SearchMatch 描述历史与屏幕全文搜索的一条命中结果
type SearchMatch struct {
	AbsLine  int
	StartCol int
	EndCol   int
}

// SearchOptions 定义终端全文搜索的高级匹配条件
type SearchOptions struct {
	Query         string
	Regex         bool
	CaseSensitive bool
	WholeWord     bool
}

// OutputWatchConfig 描述终端静默超时与关键词正则监控配置
type OutputWatchConfig struct {
	Enabled    bool   `json:"enabled"`
	SilenceSec int    `json:"silenceSec"`
	Pattern    string `json:"pattern"`
	NotifyOnce bool   `json:"notifyOnce"`
}

// lineTimestampRing 以紧凑无指针环形数组记录每条逻辑行的最近写入时间戳（UnixMilli）
type lineTimestampRing struct {
	buf   []int64
	head  int
	count int
}

func (r *lineTimestampRing) reset() {
	r.head = 0
	r.count = 0
}

func (r *lineTimestampRing) dropFront(n int) {
	if n <= 0 || r.count == 0 {
		return
	}
	if n >= r.count {
		r.reset()
		return
	}
	r.head = (r.head + n) % len(r.buf)
	r.count -= n
}

func (r *lineTimestampRing) capLimit(maxEntries int) {
	if maxEntries <= 0 {
		r.reset()
		return
	}
	if r.count > maxEntries {
		r.dropFront(r.count - maxEntries)
	}
}

func (r *lineTimestampRing) set(idx int, ts int64, maxCap int) {
	if idx < 0 {
		return
	}
	if maxCap < 64 {
		maxCap = 64
	}
	if idx >= maxCap {
		drop := idx - maxCap + 1
		r.dropFront(drop)
		idx -= drop
	}
	if idx >= len(r.buf) {
		newCap := len(r.buf) * 2
		if newCap < 64 {
			newCap = 64
		}
		for newCap <= idx {
			newCap *= 2
		}
		if newCap > maxCap {
			newCap = maxCap
		}
		next := make([]int64, newCap)
		if r.count > 0 && len(r.buf) > 0 {
			copyCount := r.count
			if copyCount > newCap {
				copyCount = newCap
			}
			first := len(r.buf) - r.head
			if first > copyCount {
				first = copyCount
			}
			copy(next, r.buf[r.head:r.head+first])
			if first < copyCount {
				copy(next[first:], r.buf[:copyCount-first])
			}
			r.count = copyCount
		}
		r.buf = next
		r.head = 0
	}
	if idx >= r.count {
		for i := r.count; i < idx; i++ {
			r.buf[(r.head+i)%len(r.buf)] = 0
		}
		r.count = idx + 1
	}
	r.buf[(r.head+idx)%len(r.buf)] = ts
}

func (r *lineTimestampRing) get(idx int) int64 {
	if idx < 0 || idx >= r.count || len(r.buf) == 0 {
		return 0
	}
	return r.buf[(r.head+idx)%len(r.buf)]
}

// SessionHooks 定义终端状态机向工作台回调的事件钩子
type SessionHooks struct {
	OnDirty func()
	OnTitle func(title string)
	OnCWD   func(cwd string)
	OnBell  func()
	OnExit  func(err error)
}

// Session 管理一个独立内嵌终端实例（VT 状态机 + 16ms 帧合并 Worker + 滚动缓冲 + 选区/搜索）
type Session struct {
	ID       string
	stream   Stream
	emu      *vt.SafeEmulator
	hooks    SessionHooks

	mu           sync.RWMutex
	cols         int
	rows         int
	sbLimit      int
	tsRing       lineTimestampRing
	title        string
	cwd          string
	scrollOffset int
	revision     uint64
	visible      atomic.Bool
	paused       atomic.Bool
	dirty        atomic.Bool
	closed       atomic.Bool
	exited       atomic.Bool
	exitErr      error
	rxBytes      atomic.Int64
	txBytes      atomic.Int64
	resizeCh     chan [2]int
	rawWriteCh   chan []byte
	snapMu       sync.Mutex
	cachedSnap   FrameSnapshot
	cachedRev    uint64
	hasCached    bool
	pausedSnap   FrameSnapshot
	hasPaused    bool
	logMu        sync.Mutex
	logger       *SessionLogger
	watchActive  atomic.Bool
	watchMu      sync.Mutex
	watchCfg     OutputWatchConfig
	watchRe      *regexp.Regexp
	watchCb      func(reason string, detail string)
	watchCleaner ansiStreamCleaner
	watchLineBuf strings.Builder
	watchLineHit bool
	watchHasOut  bool
	watchLastOut time.Time
	watchSilSent bool
	hasZmodem    atomic.Bool
	zmodemMu     sync.Mutex
	zmodem       *ZmodemInterceptor
	stopCh       chan struct{}
	closeOnce    sync.Once
}

// NewSession 绑定底层 Stream 启动 VT 终端状态机与 16ms 帧合并工作协程
func NewSession(id string, stream Stream, cols, rows int, hooks SessionHooks) *Session {
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}
	emu := vt.NewSafeEmulator(cols, rows)
	emu.SetScrollbackSize(10000)

	s := &Session{
		ID:         id,
		stream:     stream,
		emu:        emu,
		hooks:      hooks,
		cols:       cols,
		rows:       rows,
		sbLimit:    10000,
		resizeCh:   make(chan [2]int, 1),
		rawWriteCh: make(chan []byte, 64),
		stopCh:     make(chan struct{}),
	}
	s.visible.Store(true)

	emu.SetCallbacks(vt.Callbacks{
		Title: func(title string) {
			t := strings.TrimSpace(title)
			s.mu.Lock()
			changed := s.title != t
			s.title = t
			if changed {
				s.revision++
			}
			s.mu.Unlock()
			if changed && s.hooks.OnTitle != nil {
				s.hooks.OnTitle(t)
			}
		},
		WorkingDirectory: func(raw string) {
			parsed := parseOSC7Path(raw)
			if parsed == "" {
				return
			}
			s.mu.Lock()
			changed := s.cwd != parsed
			s.cwd = parsed
			if changed {
				s.revision++
			}
			s.mu.Unlock()
			if changed && s.hooks.OnCWD != nil {
				s.hooks.OnCWD(parsed)
			}
		},
		Bell: func() {
			if s.hooks.OnBell != nil {
				s.hooks.OnBell()
			}
		},
	})

	go s.readLoop()
	go s.writeLoop()
	go s.rawWriteLoop()
	go s.resizeLoop()
	go s.frameCoalesceLoop()
	return s
}

// SetScrollbackSize 动态调整当前终端历史回滚缓冲上限（行数）
func (s *Session) SetScrollbackSize(lines int) {
	if lines < 500 {
		lines = 500
	}
	if lines > 100000 {
		lines = 100000
	}
	s.mu.Lock()
	s.sbLimit = lines
	s.tsRing.capLimit(lines + s.rows)
	s.mu.Unlock()
	if s.emu != nil {
		s.emu.SetScrollbackSize(lines)
	}
}

// SetPaused 冻结或恢复终端显示快照；暂停期间底层流持续读取不阻塞管道
func (s *Session) SetPaused(paused bool) {
	if paused {
		if s.paused.Load() {
			return
		}
		snap := s.liveSnapshot()
		s.snapMu.Lock()
		s.pausedSnap = snap
		s.hasPaused = true
		s.snapMu.Unlock()
		s.paused.Store(true)
		s.markDirty()
		return
	}

	if !s.paused.Swap(false) {
		return
	}
	s.snapMu.Lock()
	s.hasPaused = false
	s.pausedSnap = FrameSnapshot{}
	s.snapMu.Unlock()
	s.markDirty()
	if s.visible.Load() && s.hooks.OnDirty != nil {
		s.hooks.OnDirty()
	}
}

// IsPaused 返回当前终端画面是否处于暂停/冻结态
func (s *Session) IsPaused() bool {
	return s.paused.Load()
}

// SetVisible 切换会话可见性（隐藏标签页只推进状态机，不触发主线程帧刷新）
func (s *Session) SetVisible(v bool) {
	prev := s.visible.Swap(v)
	if v && !prev {
		s.markDirty()
		if s.hooks.OnDirty != nil {
			s.hooks.OnDirty()
		}
	}
}

// IsExited 返回底层进程或 SSH Shell 是否已退出
func (s *Session) IsExited() bool {
	return s.exited.Load()
}

// Stats 返回已收发字节统计
func (s *Session) Stats() (rx, tx int64) {
	return s.rxBytes.Load(), s.txBytes.Load()
}

// CWD 返回最近一次经 OSC 7 上报的当前工作目录
func (s *Session) CWD() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cwd
}

// Title 返回最近一次经 OSC 0/2 上报的终端标题
func (s *Session) Title() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.title
}

// Size 返回当前终端行列数
func (s *Session) Size() (cols, rows int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cols, s.rows
}

// Resize 调整虚拟终端尺寸，并将远端 PTY WindowChange 异步合并派发（永不阻塞 UI 主线程）
func (s *Session) Resize(cols, rows int) {
	if cols < 10 {
		cols = 10
	}
	if rows < 4 {
		rows = 4
	}
	s.mu.Lock()
	if s.cols == cols && s.rows == rows {
		s.mu.Unlock()
		return
	}
	s.cols = cols
	s.rows = rows
	s.revision++
	s.mu.Unlock()

	s.emu.Resize(cols, rows)
	if s.stream != nil && !s.closed.Load() {
		// 单槽覆盖合并：拖拽分屏时仅向远端发送最新尺寸，零网络阻塞
		select {
		case <-s.resizeCh:
		default:
		}
		select {
		case s.resizeCh <- [2]int{cols, rows}:
		default:
		}
	}
	s.markDirty()
}

// ScrollOffset 返回当前向上回看的历史行数偏移（0 表示贴底实时输出）
func (s *Session) ScrollOffset() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scrollOffset
}

// ScrollBy 按相对行数滚动历史缓冲（正数向上看历史，负数向下回最新）
func (s *Session) ScrollBy(delta int) {
	if s.emu.IsAltScreen() {
		return
	}
	maxOff := s.emu.ScrollbackLen()
	s.mu.Lock()
	next := s.scrollOffset + delta
	if next < 0 {
		next = 0
	}
	if next > maxOff {
		next = maxOff
	}
	changed := next != s.scrollOffset
	s.scrollOffset = next
	if changed {
		s.revision++
	}
	s.mu.Unlock()
	if changed {
		s.markDirty()
	}
}

// ScrollToBottom 立即滚回最新输出底部
func (s *Session) ScrollToBottom() {
	s.mu.Lock()
	changed := s.scrollOffset != 0
	s.scrollOffset = 0
	if changed {
		s.revision++
	}
	s.mu.Unlock()
	if changed {
		s.markDirty()
	}
}

// SendKey 向终端发送按键事件（自动按当前 DECCKM / 修饰键编码）
func (s *Session) SendKey(k uv.KeyEvent) {
	if s.closed.Load() {
		return
	}
	s.ScrollToBottom()
	s.emu.SendKey(k)
}

// SendText 发送已提交文本（含中文 IME 上屏）
func (s *Session) SendText(text string) {
	if s.closed.Load() || text == "" {
		return
	}
	s.ScrollToBottom()
	s.emu.SendText(text)
}

// Paste 粘贴文本（自动遵循 Bracketed Paste 模式）
func (s *Session) Paste(text string) {
	if s.closed.Load() || text == "" {
		return
	}
	s.ScrollToBottom()
	s.emu.Paste(text)
}

// SendMouse 向终端发送鼠标事件（仅在远端程序启用了鼠标上报时生效）
func (s *Session) SendMouse(m uv.MouseEvent) {
	if s.closed.Load() {
		return
	}
	s.emu.SendMouse(m)
}

// SendRaw 异步向底层传输流写入字节（用于 MultiExec 广播、快捷命令与控制字节，绝不阻塞 UI 主线程）
func (s *Session) SendRaw(data []byte) error {
	if s.closed.Load() || s.stream == nil || len(data) == 0 {
		return nil
	}
	s.ScrollToBottom()
	cp := append([]byte(nil), data...)
	select {
	case s.rawWriteCh <- cp:
		return nil
	case <-s.stopCh:
		return io.ErrClosedPipe
	default:
		// 队列极少满载时转交异步协程发送，保障主线程零卡顿
		go func() {
			if s.closed.Load() || s.stream == nil {
				return
			}
			n, _ := s.stream.Write(cp)
			s.txBytes.Add(int64(n))
		}()
		return nil
	}
}

// ClearScreen 清空当前屏幕与滚动历史
func (s *Session) ClearScreen() {
	s.emu.ClearScrollback()
	_, _ = s.emu.Write([]byte("\x1b[2J\x1b[H"))
	s.mu.Lock()
	s.tsRing.reset()
	s.scrollOffset = 0
	s.revision++
	s.mu.Unlock()
	s.dirty.Store(true)
}

// ResetTerminal 向 VT 模拟器发送 RIS (\x1bc) 重置乱码、样式与备用屏状态
func (s *Session) ResetTerminal() {
	_, _ = s.emu.Write([]byte("\x1bc"))
	s.mu.Lock()
	s.tsRing.reset()
	s.scrollOffset = 0
	s.revision++
	s.mu.Unlock()
	s.dirty.Store(true)
}

// ClearScrollback 仅清空回滚历史缓冲并复位回看偏移，保留当前屏幕内容
func (s *Session) ClearScrollback() {
	oldSb := 0
	if !s.emu.IsAltScreen() {
		oldSb = s.emu.ScrollbackLen()
	}
	s.emu.ClearScrollback()
	s.mu.Lock()
	if oldSb > 0 {
		s.tsRing.dropFront(oldSb)
	}
	s.scrollOffset = 0
	s.revision++
	s.mu.Unlock()
	s.dirty.Store(true)
}

// SetOutputWatch 配置终端静默超时或关键词正则输出监控
func (s *Session) SetOutputWatch(cfg OutputWatchConfig, onTrigger func(reason string, detail string)) {
	var compiled *regexp.Regexp
	pat := strings.TrimSpace(cfg.Pattern)
	if cfg.Enabled && pat != "" {
		if re, err := regexp.Compile(pat); err == nil {
			compiled = re
		} else {
			compiled = regexp.MustCompile(regexp.QuoteMeta(pat))
		}
	}
	cfg.Pattern = pat

	s.watchMu.Lock()
	s.watchCfg = cfg
	s.watchRe = compiled
	s.watchCb = onTrigger
	s.watchCleaner = ansiStreamCleaner{}
	s.watchLineBuf.Reset()
	s.watchLineHit = false
	s.watchHasOut = false
	s.watchLastOut = time.Time{}
	s.watchSilSent = false
	active := cfg.Enabled && onTrigger != nil && (cfg.SilenceSec > 0 || compiled != nil)
	s.watchActive.Store(active)
	s.watchMu.Unlock()
}

// OutputWatch 返回当前终端输出监控配置快照
func (s *Session) OutputWatch() OutputWatchConfig {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.watchCfg
}

// SetZmodemCallbacks 挂载或卸载 Zmodem (rz/sz) 流拦截与文件收发回调
func (s *Session) SetZmodemCallbacks(cb ZmodemCallbacks) {
	s.zmodemMu.Lock()
	if cb.isZero() {
		old := s.zmodem
		s.zmodem = nil
		s.hasZmodem.Store(false)
		s.zmodemMu.Unlock()
		if old != nil {
			old.Cancel()
		}
		return
	}
	if s.zmodem == nil {
		s.zmodem = NewZmodemInterceptor(cb)
	} else {
		s.zmodem.SetCallbacks(cb)
	}
	s.hasZmodem.Store(true)
	s.zmodemMu.Unlock()
}

// CancelZmodem 取消当前进行中的 Zmodem 文件传输并恢复普通终端透传
func (s *Session) CancelZmodem() {
	s.zmodemMu.Lock()
	zm := s.zmodem
	s.zmodemMu.Unlock()
	if zm != nil {
		zm.Cancel()
	}
}

// IsZmodemActive 返回当前会话是否正处于 Zmodem 协议接管状态
func (s *Session) IsZmodemActive() bool {
	if !s.hasZmodem.Load() {
		return false
	}
	s.zmodemMu.Lock()
	zm := s.zmodem
	s.zmodemMu.Unlock()
	if zm == nil {
		return false
	}
	return zm.IsActive()
}

func (s *Session) writeStreamDirect(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if s.closed.Load() || s.stream == nil {
		return io.ErrClosedPipe
	}
	n, err := s.stream.Write(data)
	if n > 0 {
		s.txBytes.Add(int64(n))
	}
	return err
}

// TailPlainText 提取终端尾部最多 maxLines 行非空纯文本（供宏 Expect 与诊断复用）
func (s *Session) TailPlainText(maxLines int) string {
	if maxLines <= 0 {
		maxLines = 50
	}
	alt := s.emu.IsAltScreen()
	sbLen := 0
	if !alt {
		sbLen = s.emu.ScrollbackLen()
	}
	cols, rows := s.Size()
	totalLines := sbLen + rows
	if totalLines <= 0 || cols <= 0 {
		return ""
	}

	endLine := -1
	for line := totalLines - 1; line >= 0; line-- {
		if strings.TrimRight(s.readPlainLine(line, alt, sbLen, cols), " ") != "" {
			endLine = line
			break
		}
	}
	if endLine < 0 {
		return ""
	}
	startLine := endLine - maxLines + 1
	if startLine < 0 {
		startLine = 0
	}

	var out strings.Builder
	for line := startLine; line <= endLine; line++ {
		out.WriteString(strings.TrimRight(s.readPlainLine(line, alt, sbLen, cols), " "))
		if line < endLine {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func (s *Session) readPlainLine(absLine int, alt bool, sbLen int, cols int) string {
	var lb strings.Builder
	lb.Grow(cols)
	for col := 0; col < cols; col++ {
		var cell *uv.Cell
		if !alt && absLine < sbLen {
			cell = s.emu.ScrollbackCellAt(col, absLine)
		} else {
			cell = s.emu.CellAt(col, absLine-sbLen)
		}
		if cell == nil || cell.Width == 0 {
			continue
		}
		if cell.Content == "" {
			lb.WriteByte(' ')
		} else {
			lb.WriteString(cell.Content)
		}
	}
	return lb.String()
}

// StartLogging 开启当前会话的实时去 ANSI 日志落盘
func (s *Session) StartLogging(filePath, header string) error {
	lg, err := OpenSessionLogger(filePath, header)
	if err != nil {
		return err
	}
	s.logMu.Lock()
	old := s.logger
	s.logger = lg
	s.logMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

// StopLogging 停止并刷盘关闭当前会话日志文件
func (s *Session) StopLogging() {
	s.logMu.Lock()
	old := s.logger
	s.logger = nil
	s.logMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// IsLogging 返回当前终端是否正在录制会话日志
func (s *Session) IsLogging() bool {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	return s.logger != nil
}

// LogPath 返回当前录制中的日志文件路径
func (s *Session) LogPath() string {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if s.logger == nil {
		return ""
	}
	return s.logger.Path()
}

// ExportTranscript 将当前会话全部历史滚动缓冲与屏幕内容导出为干净纯文本
func (s *Session) ExportTranscript() string {
	alt := s.emu.IsAltScreen()
	sbLen := 0
	if !alt {
		sbLen = s.emu.ScrollbackLen()
	}
	cols, rows := s.Size()
	totalLines := sbLen + rows
	if totalLines <= 0 || cols <= 0 {
		return ""
	}
	raw := s.ExtractText(0, 0, totalLines-1, cols-1)
	return strings.TrimRight(raw, "\n") + "\n"
}

// Close 关闭终端会话并回收全部读写协程与底层流
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.stopCh)
		s.watchActive.Store(false)
		s.zmodemMu.Lock()
		zm := s.zmodem
		s.zmodem = nil
		s.hasZmodem.Store(false)
		s.zmodemMu.Unlock()
		if zm != nil {
			zm.closeQuiet()
		}
		s.StopLogging()
		if s.stream != nil {
			_ = s.stream.Close()
		}
		_ = s.emu.Close()
	})
	return nil
}

func (s *Session) markDirty() {
	s.mu.Lock()
	s.revision++
	s.mu.Unlock()
	s.dirty.Store(true)
}

func (s *Session) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.stream.Read(buf)
		if n > 0 {
			s.rxBytes.Add(int64(n))
			data := buf[:n]
			if s.hasZmodem.Load() {
				s.zmodemMu.Lock()
				zm := s.zmodem
				s.zmodemMu.Unlock()
				if zm != nil {
					pass, _ := zm.ProcessInbound(data, s.writeStreamDirect)
					data = pass
				}
			}
			if len(data) > 0 {
				s.logMu.Lock()
				lg := s.logger
				s.logMu.Unlock()
				if lg != nil {
					lg.WriteRaw(data)
				}

				altBefore := s.emu.IsAltScreen()
				beforeSb, beforeY := 0, 0
				if !altBefore {
					beforeSb = s.emu.ScrollbackLen()
					beforeY = s.emu.CursorPosition().Y
				}
				_, _ = s.emu.Write(data)
				altAfter := s.emu.IsAltScreen()
				afterSb, afterY := 0, 0
				if !altAfter {
					afterSb = s.emu.ScrollbackLen()
					afterY = s.emu.CursorPosition().Y
				}
				nowMs := time.Now().UnixMilli()
				lfCount := bytes.Count(data, []byte{'\n'})

				// 更新行时间戳并在历史回看态保持相对视口稳定
				s.mu.Lock()
				if !altBefore && !altAfter {
					s.updateLineTimestampsLocked(beforeSb, beforeY, afterSb, afterY, lfCount, nowMs)
				}
				if s.scrollOffset > 0 {
					maxOff := afterSb
					if altAfter {
						maxOff = 0
					}
					if s.scrollOffset > maxOff {
						s.scrollOffset = maxOff
					}
				}
				s.revision++
				s.mu.Unlock()
				s.dirty.Store(true)

				if s.watchActive.Load() {
					s.feedOutputWatch(data)
				}
			}
		}
		if err != nil {
			s.exited.Store(true)
			if err != io.EOF && !s.closed.Load() {
				s.mu.Lock()
				s.exitErr = err
				s.mu.Unlock()
				_, _ = s.emu.Write([]byte("\r\n\x1b[31m" + i18n.Tf("t_err_term_session_disconnected", i18n.Args{"err": i18n.FormatError(err)}) + "\x1b[0m\r\n"))
			} else if !s.closed.Load() {
				_, _ = s.emu.Write([]byte("\r\n\x1b[90m" + i18n.T("t_err_term_session_ended") + "\x1b[0m\r\n"))
			}
			s.markDirty()
			if s.hooks.OnDirty != nil {
				s.hooks.OnDirty()
			}
			if s.hooks.OnExit != nil && !s.closed.Load() {
				if err == io.EOF {
					s.hooks.OnExit(nil)
				} else {
					s.hooks.OnExit(err)
				}
			}
			return
		}
	}
}

func (s *Session) updateLineTimestampsLocked(beforeSb, beforeY, afterSb, afterY, lfCount int, nowMs int64) {
	maxCap := s.sbLimit + s.rows
	if maxCap < 64 {
		maxCap = 64
	}
	if afterSb > beforeSb {
		startAbs := beforeSb + beforeY
		endAbs := afterSb + afterY
		if startAbs > endAbs {
			startAbs, endAbs = endAbs, startAbs
		}
		for abs := startAbs; abs <= endAbs; abs++ {
			s.tsRing.set(abs, nowMs, maxCap)
		}
	} else if afterSb >= s.sbLimit && lfCount > 0 && beforeY+lfCount >= s.rows {
		scrolled := beforeY + lfCount - (s.rows - 1)
		if scrolled > 0 {
			s.tsRing.dropFront(scrolled)
		}
		endAbs := afterSb + afterY
		startAbs := endAbs - lfCount
		if startAbs < 0 {
			startAbs = 0
		}
		for abs := startAbs; abs <= endAbs; abs++ {
			s.tsRing.set(abs, nowMs, maxCap)
		}
	} else {
		y0, y1 := beforeY, afterY
		if y0 > y1 {
			y0, y1 = y1, y0
		}
		for y := y0; y <= y1; y++ {
			s.tsRing.set(afterSb+y, nowMs, maxCap)
		}
	}
	s.tsRing.capLimit(maxCap)
}

func (s *Session) feedOutputWatch(raw []byte) {
	type watchEvent struct {
		cb     func(reason string, detail string)
		detail string
	}
	var events []watchEvent

	s.watchMu.Lock()
	if !s.watchCfg.Enabled || s.watchCb == nil {
		s.watchMu.Unlock()
		return
	}
	s.watchHasOut = true
	s.watchLastOut = time.Now()
	s.watchSilSent = false

	if s.watchRe != nil {
		re := s.watchRe
		cb := s.watchCb
		notifyOnce := s.watchCfg.NotifyOnce
		fired := false

		checkBuf := func() {
			if fired && notifyOnce {
				return
			}
			if s.watchLineHit || s.watchLineBuf.Len() == 0 {
				return
			}
			line := s.watchLineBuf.String()
			if re.MatchString(line) {
				s.watchLineHit = true
				fired = true
				events = append(events, watchEvent{cb: cb, detail: strings.TrimSpace(line)})
				if notifyOnce {
					s.watchCfg.Enabled = false
					s.watchActive.Store(false)
				}
			}
		}

		s.watchCleaner.writeBytes(raw, func(ch rune) {
			if fired && notifyOnce {
				return
			}
			if ch == '\n' {
				checkBuf()
				s.watchLineBuf.Reset()
				s.watchLineHit = false
				return
			}
			// 防止无换行超长输出无限扩张缓冲
			if s.watchLineBuf.Len() >= 4096 {
				tail := s.watchLineBuf.String()
				if len(tail) > 2048 {
					tail = tail[len(tail)-2048:]
				}
				s.watchLineBuf.Reset()
				s.watchLineBuf.WriteString(tail)
			}
			s.watchLineBuf.WriteRune(ch)
		})
		// 无换行提示符场景（如 "Opt> " / "password:"）同样立即检测
		checkBuf()
	}
	s.watchMu.Unlock()

	for _, ev := range events {
		ev.cb("pattern", ev.detail)
	}
}

func (s *Session) checkOutputWatchSilence() {
	if !s.watchActive.Load() {
		return
	}
	s.watchMu.Lock()
	if !s.watchCfg.Enabled || s.watchCfg.SilenceSec <= 0 || !s.watchHasOut || s.watchSilSent || s.watchCb == nil {
		s.watchMu.Unlock()
		return
	}
	threshold := time.Duration(s.watchCfg.SilenceSec) * time.Second
	if time.Since(s.watchLastOut) < threshold {
		s.watchMu.Unlock()
		return
	}
	s.watchSilSent = true
	cb := s.watchCb
	detail := fmt.Sprintf("No output for %ds", s.watchCfg.SilenceSec)
	if s.watchCfg.NotifyOnce {
		s.watchCfg.Enabled = false
		s.watchActive.Store(false)
	}
	s.watchMu.Unlock()

	cb("silence", detail)
}

func (s *Session) writeLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := s.emu.Read(buf)
		if n > 0 && s.stream != nil && !s.closed.Load() {
			wn, werr := s.stream.Write(buf[:n])
			s.txBytes.Add(int64(wn))
			if werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) rawWriteLoop() {
	for {
		select {
		case <-s.stopCh:
			return
		case data := <-s.rawWriteCh:
			if len(data) == 0 || s.stream == nil || s.closed.Load() {
				continue
			}
			wn, werr := s.stream.Write(data)
			s.txBytes.Add(int64(wn))
			if werr != nil {
				return
			}
		}
	}
}

func (s *Session) resizeLoop() {
	for {
		select {
		case <-s.stopCh:
			return
		case sz := <-s.resizeCh:
			if s.stream != nil && !s.closed.Load() {
				_ = s.stream.Resize(sz[0], sz[1])
			}
		}
	}
}

// frameCoalesceLoop 实现 NyaTerm 同款 16ms 帧合并、静默监控检测与隐藏标签降频
func (s *Session) frameCoalesceLoop() {
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			if s.watchActive.Load() {
				s.checkOutputWatchSilence()
			}
			if !s.visible.Load() || s.paused.Load() {
				continue
			}
			if s.dirty.Swap(false) && s.hooks.OnDirty != nil {
				s.hooks.OnDirty()
			}
		}
	}
}

// Snapshot 生成或直接复用当前视口的不可变渲染快照（暂停时返回冻结快照，修订号未变时 O(1) 复用）
func (s *Session) Snapshot() FrameSnapshot {
	if s.paused.Load() {
		s.snapMu.Lock()
		if s.hasPaused {
			frozen := s.pausedSnap
			s.snapMu.Unlock()
			return frozen
		}
		s.snapMu.Unlock()
	}
	return s.liveSnapshot()
}

func (s *Session) liveSnapshot() FrameSnapshot {
	s.mu.RLock()
	cols := s.cols
	rows := s.rows
	scrollOff := s.scrollOffset
	title := s.title
	cwd := s.cwd
	rev := s.revision
	s.mu.RUnlock()

	s.snapMu.Lock()
	if s.hasCached && s.cachedRev == rev && s.cachedSnap.Cols == cols && s.cachedSnap.Rows == rows && s.cachedSnap.ScrollOffset == scrollOff {
		cached := s.cachedSnap
		s.snapMu.Unlock()
		return cached
	}
	s.snapMu.Unlock()

	alt := s.emu.IsAltScreen()
	sbLen := 0
	if !alt {
		sbLen = s.emu.ScrollbackLen()
	}
	if alt {
		scrollOff = 0
	} else if scrollOff > sbLen {
		scrollOff = sbLen
	}

	curPos := s.emu.CursorPosition()
	curStyle, curBlink := s.emu.CursorStyle()
	curVisible := !s.emu.CursorHidden() && scrollOff == 0

	startAbs := sbLen - scrollOff
	lineTimestamps := make([]int64, rows)
	if !alt {
		s.mu.RLock()
		for row := 0; row < rows; row++ {
			lineTimestamps[row] = s.tsRing.get(startAbs + row)
		}
		s.mu.RUnlock()
	}

	lines := make([]SnapshotLine, rows)

	for row := 0; row < rows; row++ {
		absIdx := startAbs + row
		cells := make([]SnapshotCell, cols)
		h := fnv.New64a()

		for col := 0; col < cols; col++ {
			var c *uv.Cell
			if !alt && absIdx < sbLen {
				c = s.emu.ScrollbackCellAt(col, absIdx)
			} else {
				screenY := absIdx - sbLen
				if screenY >= 0 && screenY < rows {
					c = s.emu.CellAt(col, screenY)
				}
			}
			sc := convertCell(c)
			cells[col] = sc
			hashCell(h, sc)
		}
		lines[row] = SnapshotLine{
			AbsIndex:  absIdx,
			Timestamp: lineTimestamps[row],
			Hash:      h.Sum64(),
			Cells:     cells,
		}
	}

	snap := FrameSnapshot{
		Revision:      rev,
		Cols:          cols,
		Rows:          rows,
		ScrollbackLen: sbLen,
		ScrollOffset:  scrollOff,
		AltScreen:     alt,
		CursorX:       curPos.X,
		CursorY:       curPos.Y,
		CursorVisible: curVisible,
		CursorStyle:   curStyle,
		CursorBlink:   curBlink,
		Title:         title,
		CWD:           cwd,
		Lines:         lines,
	}

	s.snapMu.Lock()
	s.cachedSnap = snap
	s.cachedRev = rev
	s.hasCached = true
	s.snapMu.Unlock()
	return snap
}

// ExtractText 提取指定绝对坐标区间 [startLine,startCol]..[endLine,endCol] 的纯文本（支持复制选区）
func (s *Session) ExtractText(startLine, startCol, endLine, endCol int) string {
	if startLine > endLine || (startLine == endLine && startCol > endCol) {
		startLine, endLine = endLine, startLine
		startCol, endCol = endCol, startCol
	}
	alt := s.emu.IsAltScreen()
	sbLen := 0
	if !alt {
		sbLen = s.emu.ScrollbackLen()
	}
	cols, rows := s.Size()
	totalLines := sbLen + rows
	if startLine < 0 {
		startLine = 0
	}
	if endLine >= totalLines {
		endLine = totalLines - 1
	}
	var out strings.Builder
	for line := startLine; line <= endLine; line++ {
		c0, c1 := 0, cols-1
		if line == startLine {
			c0 = max(0, startCol)
		}
		if line == endLine {
			c1 = min(cols-1, endCol)
		}
		var lb strings.Builder
		for col := c0; col <= c1; col++ {
			var cell *uv.Cell
			if !alt && line < sbLen {
				cell = s.emu.ScrollbackCellAt(col, line)
			} else {
				cell = s.emu.CellAt(col, line-sbLen)
			}
			if cell == nil || cell.Width == 0 {
				continue
			}
			if cell.Content == "" {
				lb.WriteByte(' ')
			} else {
				lb.WriteString(cell.Content)
			}
		}
		out.WriteString(strings.TrimRight(lb.String(), " "))
		if line < endLine {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// Search 在 Scrollback + 当前屏幕中大小写不敏感检索子串
func (s *Session) Search(query string) []SearchMatch {
	matches, _ := s.SearchWithOptions(SearchOptions{Query: query})
	return matches
}

// SearchWithOptions 支持正则、区分大小写与全词匹配的终端全文检索
func (s *Session) SearchWithOptions(opts SearchOptions) ([]SearchMatch, error) {
	matches, _, err := s.searchInternal(opts, 500, false)
	return matches, err
}

// ExportMatchedLines 提取所有命中指定搜索条件的去重行文本，按原行序拼接返回
func (s *Session) ExportMatchedLines(opts SearchOptions) (string, int, error) {
	_, lines, err := s.searchInternal(opts, 0, true)
	if err != nil {
		return "", 0, err
	}
	if len(lines) == 0 {
		return "", 0, nil
	}
	return strings.Join(lines, "\n"), len(lines), nil
}

func compileSearchMatcher(opts SearchOptions) (*regexp.Regexp, bool, error) {
	if strings.TrimSpace(opts.Query) == "" {
		return nil, false, nil
	}
	raw := opts.Query
	if !opts.Regex {
		raw = strings.TrimSpace(raw)
	}
	var pattern string
	if opts.Regex {
		if _, err := regexp.Compile(raw); err != nil {
			return nil, false, i18n.NewError("t_err_term_invalid_search_regex", "Invalid search regex: {query}", i18n.Args{"query": opts.Query}, err)
		}
		pattern = raw
	} else {
		pattern = regexp.QuoteMeta(raw)
	}

	needPostWholeWord := false
	if opts.WholeWord {
		if opts.Regex {
			pattern = `\b(?:` + pattern + `)\b`
		} else {
			firstRune, _ := utf8.DecodeRuneInString(raw)
			lastRune, _ := utf8.DecodeLastRuneInString(raw)
			if isSearchWordRune(firstRune) && isSearchWordRune(lastRune) {
				pattern = `\b(?:` + pattern + `)\b`
			} else {
				needPostWholeWord = true
			}
		}
	}
	if !opts.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, false, i18n.NewError("t_err_term_invalid_search_regex", "Invalid search regex: {query}", i18n.Args{"query": opts.Query}, err)
	}
	return re, needPostWholeWord, nil
}

func isSearchWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isWholeWordSpan(line string, start, end int) bool {
	if start < 0 || end <= start || end > len(line) {
		return false
	}
	firstRune, _ := utf8.DecodeRuneInString(line[start:end])
	lastRune, _ := utf8.DecodeLastRuneInString(line[start:end])
	if isSearchWordRune(firstRune) && start > 0 {
		prevRune, _ := utf8.DecodeLastRuneInString(line[:start])
		if isSearchWordRune(prevRune) {
			return false
		}
	}
	if isSearchWordRune(lastRune) && end < len(line) {
		nextRune, _ := utf8.DecodeRuneInString(line[end:])
		if isSearchWordRune(nextRune) {
			return false
		}
	}
	return true
}

func (s *Session) searchInternal(opts SearchOptions, maxMatches int, collectLines bool) ([]SearchMatch, []string, error) {
	re, wholeWord, err := compileSearchMatcher(opts)
	if err != nil || re == nil {
		return nil, nil, err
	}

	alt := s.emu.IsAltScreen()
	sbLen := 0
	if !alt {
		sbLen = s.emu.ScrollbackLen()
	}
	cols, rows := s.Size()
	totalLines := sbLen + rows

	var matches []SearchMatch
	var matchedLines []string

	for line := 0; line < totalLines; line++ {
		if maxMatches > 0 && len(matches) >= maxMatches {
			break
		}
		var sb strings.Builder
		colMap := make([]int, 0, cols)
		for col := 0; col < cols; col++ {
			var cell *uv.Cell
			if !alt && line < sbLen {
				cell = s.emu.ScrollbackCellAt(col, line)
			} else {
				cell = s.emu.CellAt(col, line-sbLen)
			}
			if cell == nil || cell.Width == 0 {
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			for i := 0; i < len(ch); i++ {
				colMap = append(colMap, col)
			}
			sb.WriteString(ch)
		}

		// 去除行尾空白填充，确保正则行尾锚点 ($) 与导出行整洁
		trimmed := strings.TrimRight(sb.String(), " ")
		if trimmed == "" {
			continue
		}
		locs := re.FindAllStringIndex(trimmed, -1)
		if len(locs) == 0 {
			continue
		}

		lineHit := false
		for _, loc := range locs {
			byteStart, byteEnd := loc[0], loc[1]
			if byteEnd <= byteStart {
				continue
			}
			if wholeWord && !isWholeWordSpan(trimmed, byteStart, byteEnd) {
				continue
			}
			lineHit = true
			if !collectLines && byteStart < len(colMap) {
				startCol := colMap[byteStart]
				endCol := startCol + 1
				if byteEnd-1 < len(colMap) {
					endCol = colMap[byteEnd-1] + 1
				}
				matches = append(matches, SearchMatch{
					AbsLine:  line,
					StartCol: startCol,
					EndCol:   endCol,
				})
				if maxMatches > 0 && len(matches) >= maxMatches {
					break
				}
			}
		}
		if collectLines && lineHit {
			matchedLines = append(matchedLines, trimmed)
		}
	}
	return matches, matchedLines, nil
}

// ScrollToAbsLine 将视口滚动到指定绝对行号附近（用于搜索结果跳转）
func (s *Session) ScrollToAbsLine(absLine int) {
	if s.emu.IsAltScreen() {
		return
	}
	sbLen := s.emu.ScrollbackLen()
	_, rows := s.Size()
	desiredTop := absLine - rows/3
	if desiredTop < 0 {
		desiredTop = 0
	}
	offset := sbLen - desiredTop
	if offset < 0 {
		offset = 0
	}
	if offset > sbLen {
		offset = sbLen
	}
	s.mu.Lock()
	s.scrollOffset = offset
	s.revision++
	s.mu.Unlock()
	s.markDirty()
}

func convertCell(c *uv.Cell) SnapshotCell {
	if c == nil {
		return SnapshotCell{
			Text:  " ",
			Width: 1,
			Fg:    CellColor{Default: true},
			Bg:    CellColor{Default: true},
		}
	}
	text := c.Content
	if text == "" && c.Width > 0 {
		text = " "
	}
	return SnapshotCell{
		Text:      text,
		Width:     c.Width,
		Fg:        convertColor(c.Style.Fg),
		Bg:        convertColor(c.Style.Bg),
		Bold:      c.Style.Attrs&uv.AttrBold != 0,
		Faint:     c.Style.Attrs&uv.AttrFaint != 0,
		Italic:    c.Style.Attrs&uv.AttrItalic != 0,
		Underline: c.Style.Underline != uv.UnderlineNone,
		Strike:    c.Style.Attrs&uv.AttrStrikethrough != 0,
		Reverse:   c.Style.Attrs&uv.AttrReverse != 0,
		LinkURL:   c.Link.URL,
	}
}

func convertColor(col color.Color) CellColor {
	if col == nil {
		return CellColor{Default: true}
	}
	switch v := col.(type) {
	case ansi.BasicColor:
		return CellColor{Indexed: true, Index: uint8(v)}
	case ansi.IndexedColor:
		return CellColor{Indexed: true, Index: uint8(v)}
	default:
		r, g, b, a := col.RGBA()
		if a == 0 {
			return CellColor{Default: true}
		}
		return CellColor{
			R: uint8(r >> 8),
			G: uint8(g >> 8),
			B: uint8(b >> 8),
		}
	}
}

func hashCell(h interface{ Write([]byte) (int, error) }, sc SnapshotCell) {
	var flags byte
	if sc.Bold {
		flags |= 1
	}
	if sc.Italic {
		flags |= 2
	}
	if sc.Underline {
		flags |= 4
	}
	if sc.Strike {
		flags |= 8
	}
	if sc.Reverse {
		flags |= 16
	}
	if sc.Faint {
		flags |= 32
	}
	var buf [12]byte
	buf[0] = byte(sc.Width)
	buf[1] = flags
	if sc.Fg.Default {
		buf[2] = 1
	} else if sc.Fg.Indexed {
		buf[2] = 2
		buf[3] = sc.Fg.Index
	} else {
		buf[2] = 3
		buf[3], buf[4], buf[5] = sc.Fg.R, sc.Fg.G, sc.Fg.B
	}
	if sc.Bg.Default {
		buf[6] = 1
	} else if sc.Bg.Indexed {
		buf[6] = 2
		buf[7] = sc.Bg.Index
	} else {
		buf[6] = 3
		buf[7], buf[8], buf[9] = sc.Bg.R, sc.Bg.G, sc.Bg.B
	}
	_, _ = h.Write(buf[:])
	if sc.Text != "" {
		_, _ = h.Write([]byte(sc.Text))
	}
}

// parseOSC7Path 解析标准 OSC 7 (file://hostname/path/to/dir) 为规范化路径
func parseOSC7Path(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			decoded, uerr := url.PathUnescape(u.Path)
			if uerr == nil && decoded != "" {
				return decoded
			}
			return u.Path
		}
	}
	if strings.HasPrefix(s, "/") {
		return s
	}
	return ""
}
