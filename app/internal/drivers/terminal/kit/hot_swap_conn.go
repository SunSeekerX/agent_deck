package termkit

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// HotSwapResetSequence 在热重启新一轮会话前注入前端 VT 仿真器：
// 通过 DECSTR (\x1b[!p) 软重置并显式关闭上一进程可能遗留的 Bracketed Paste、鼠标追踪与备用屏模式，
// 同时完整保留主屏全部滚动缓冲历史。
const HotSwapResetSequence = "\x1b[!p\x1b[?2004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1049l\r\n"

var (
	// ErrReconnectConnClosed 表示连接已显式关闭，不可继续读写或重启。
	ErrReconnectConnClosed = errors.New("termkit: reconnectable conn closed")
	// ErrNoSpawnFunc 表示未配置底层 PTY 工厂函数，无法执行初始拉起或热重启。
	ErrNoSpawnFunc = errors.New("termkit: spawn func is not configured")
)

// PTYSpawnFunc 启动一个新的底层 PTY 连接，返回读写连接与退出码查询回调（可为 nil）。
type PTYSpawnFunc func(cols, rows int) (conn io.ReadWriteCloser, exitCodeFn func() int, err error)

// FrontendTerminalResizer serializes native VT and PTY resize without injecting output.
type FrontendTerminalResizer interface {
	SetConPTYCompatibility(enabled bool)
	ResizePixels(cols, rows, cellWidth, cellHeight int)
}

type frontendResizerBox struct {
	fe FrontendTerminalResizer
}

type feResizeReq struct {
	cols  int
	rows  int
	cellW int
	cellH int
	done  chan error
}

type readPumpItem struct {
	data []byte
	buf  []byte
	err  error
}

type connReadPump struct {
	conn    io.ReadWriteCloser
	gen     uint64
	ch      chan readPumpItem
	recycle chan []byte
	stopCh  chan struct{}
	stopOne sync.Once
}

func startConnReadPump(conn io.ReadWriteCloser, gen uint64, closeCh <-chan struct{}) *connReadPump {
	p := &connReadPump{
		conn:    conn,
		gen:     gen,
		ch:      make(chan readPumpItem, 1),
		recycle: make(chan []byte, 2),
		stopCh:  make(chan struct{}),
	}
	p.recycle <- make([]byte, 32*1024)
	p.recycle <- make([]byte, 32*1024)
	go func() {
		defer close(p.ch)
		for {
			var buf []byte
			select {
			case buf = <-p.recycle:
			case <-p.stopCh:
				return
			case <-closeCh:
				return
			}
			n, err := conn.Read(buf)
			if n > 0 {
				select {
				case p.ch <- readPumpItem{data: buf[:n], buf: buf, err: err}:
				case <-p.stopCh:
					return
				case <-closeCh:
					return
				}
				if err != nil {
					return
				}
				continue
			}
			select {
			case p.recycle <- buf:
			default:
			}
			if err != nil {
				select {
				case p.ch <- readPumpItem{err: err}:
				case <-p.stopCh:
				case <-closeCh:
				}
				return
			}
		}
	}()
	return p
}

func (p *connReadPump) stop() {
	if p == nil {
		return
	}
	p.stopOne.Do(func() {
		close(p.stopCh)
	})
}

// ReconnectableOptions 配置零改 MyGo 热重连与旁路代理连接。
type ReconnectableOptions struct {
	InitialConn       io.ReadWriteCloser
	InitialExitCodeFn func() int
	InitialCols       int
	InitialRows       int
	// WaitForInitialResize > 0 时，首次 Read 会短暂等待视图布局下发真实行列尺寸（收到首次有效 Resize、Write 或超时即立即拉起），
	// 避免 ConPTY 以默认 80×24 抢跑后再被底部窄高终端坞压矮导致首屏提示符错位或被清行。
	WaitForInitialResize time.Duration
	Spawn                PTYSpawnFunc
	// DisableKeepAlive 为 false（默认）时，底层进程退出不向前端返回 EOF，而是输出退出横幅并等待 Restart/Close。
	DisableKeepAlive bool
	// OnProcessExit 在底层进程退出时触发（非热替换/显式关闭场景）。
	OnProcessExit func(exitCode int)
	// FormatExitBanner 由调用方提供本地化退出横幅文本，驱动层绝不硬编码中英文 UI 文案。
	FormatExitBanner func(exitCode int) string
	// OnReadOnlyBlocked 在只读模式拦截 Write 时触发（可为 nil）。
	OnReadOnlyBlocked func()
}

type reconnectState uint8

const (
	reconnectStateInit reconnectState = iota
	reconnectStateRunning
	reconnectStateExited
	reconnectStateClosed
)

type outputWatcherBox struct {
	fn func([]byte)
}

type namedOutputWatcher struct {
	id string
	fn func([]byte)
}

type streamLoggerBinding struct {
	writer io.Writer
	wg     sync.WaitGroup
}

// ReconnectableConn 透明包裹底层 PTY 连接与工厂函数，实现 io.ReadWriteCloser + Resize + ClearConsole：
//   - 进程退出保活：不向前端 mygo 返回 EOF，输出由调用方本地化的退出横幅并阻塞等待 Restart() 或 Close()；
//   - 无缝热重启：Restart() 先注入 DECSTR 与模式清理序列（完整保留滚动历史），再拉起全新底层 ConPTY 续读；
//   - 5 个零空闲开销旁路钩子：只读拦截、统一 OSC 流嗅探、DebugTap 双向镜像、流式日志记录、输出监控回调。
type ReconnectableConn struct {
	restartMu sync.Mutex
	mu        sync.Mutex
	writeMu   sync.Mutex
	closeOnce sync.Once

	state          reconnectState
	closed         bool
	eofReached     bool
	keepAlive      bool
	generation     uint64
	inputVersion   atomic.Uint64
	cols           int
	rows           int
	feCols         int
	feRows         int
	feCellW        int
	feCellH        int
	waitForResize  time.Duration
	initialResized bool
	curConn        io.ReadWriteCloser
	curExitFn      func() int
	spawnFn        PTYSpawnFunc
	injectedBuf    []byte

	lastExitCode int
	hasLastExit  bool

	onProcessExit     func(exitCode int)
	formatExitBanner  func(exitCode int) string
	onReadOnlyBlocked func()

	wakeCh        chan struct{}
	resizeCh      chan struct{}
	closeCh       chan struct{}
	feResizeReqCh chan feResizeReq
	readerDoneCh  chan struct{}
	readerDoneOne sync.Once
	readerStarted atomic.Bool

	frontendResizer atomic.Pointer[frontendResizerBox]

	// 仅 Read 协程自用的泵与余量缓冲（零锁）
	pump          *connReadPump
	pumpPending   []byte
	pumpPendBuf   []byte
	pumpPendErr   error
	pumpPendGen   uint64
	pumpPendConn  io.ReadWriteCloser
	pumpPendExitF func() int

	// 5 个极轻并发安全旁路钩子（未启用时仅 1 次原子加载，零锁竞争、零分配）
	readOnly         atomic.Bool
	sniffer          atomic.Pointer[TerminalStreamSniffer]
	debugTap         atomic.Pointer[DebugTapPipe]
	outputWatcher    atomic.Pointer[outputWatcherBox]
	extraWatchMu     sync.Mutex
	extraWatchers    atomic.Pointer[[]namedOutputWatcher]
	hasLogger        atomic.Bool
	logSetMu         sync.Mutex
	logMu            sync.Mutex
	streamLogger     *streamLoggerBinding
	osc7501ReplyBusy atomic.Bool
}

// NewReconnectableConn 创建热重连代理连接；若 InitialConn 为 nil 则在首次 Read/Write 时惰性调用 Spawn。
func NewReconnectableConn(opts ReconnectableOptions) *ReconnectableConn {
	cols := opts.InitialCols
	if cols <= 0 {
		cols = 80
	}
	rows := opts.InitialRows
	if rows <= 0 {
		rows = 24
	}
	state := reconnectStateInit
	var gen uint64
	if opts.InitialConn != nil {
		state = reconnectStateRunning
		gen = 1
	}
	return &ReconnectableConn{
		state:             state,
		keepAlive:         !opts.DisableKeepAlive,
		generation:        gen,
		cols:              cols,
		rows:              rows,
		waitForResize:     opts.WaitForInitialResize,
		curConn:           opts.InitialConn,
		curExitFn:         opts.InitialExitCodeFn,
		spawnFn:           opts.Spawn,
		onProcessExit:     opts.OnProcessExit,
		formatExitBanner:  opts.FormatExitBanner,
		onReadOnlyBlocked: opts.OnReadOnlyBlocked,
		wakeCh:            make(chan struct{}, 1),
		resizeCh:          make(chan struct{}, 1),
		closeCh:           make(chan struct{}),
		feResizeReqCh:     make(chan feResizeReq),
		readerDoneCh:      make(chan struct{}),
	}
}

// SetFrontendResizer 绑定前端 VT 仿真器缩放控制接口（需配合 terminal.Options.ResizeByConn = true）。
// 绑定后，ResizePixels 将在 Read 协程内原子完成「前端无拉回缩放 + 底层 PTY 缩放」，彻底杜绝 ConPTY 历史断层。
func (r *ReconnectableConn) SetFrontendResizer(fe FrontendTerminalResizer) {
	if r == nil {
		return
	}
	if fe == nil {
		r.frontendResizer.Store(nil)
		return
	}
	fe.SetConPTYCompatibility(true)
	r.frontendResizer.Store(&frontendResizerBox{fe: fe})
	r.mu.Lock()
	cols, rows, cellW, cellH := r.cols, r.rows, r.feCellW, r.feCellH
	readyToSync := r.state != reconnectStateInit || r.waitForResize <= 0 || r.initialResized
	synced := r.feCols == cols && r.feRows == rows && r.feCols > 0
	r.mu.Unlock()
	if readyToSync && !synced && cols > 0 && rows > 0 {
		_ = r.ResizePixels(cols, rows, cellW, cellH)
	}
}

// SetReadOnly 动态切换终端只读锁定状态（只读态直接丢弃 Write 并触发 OnReadOnlyBlocked）。
func (r *ReconnectableConn) SetReadOnly(ro bool) {
	if r == nil {
		return
	}
	r.readOnly.Store(ro)
}

// IsReadOnly 返回当前是否处于只读锁定状态。
func (r *ReconnectableConn) IsReadOnly() bool {
	if r == nil {
		return false
	}
	return r.readOnly.Load()
}

// SetSniffer 绑定（或传入 nil 解绑）统一流式 OSC 嗅探器，并自动接管 OSC 7501 能力探针应答。
func (r *ReconnectableConn) SetSniffer(s *TerminalStreamSniffer) {
	if r == nil {
		return
	}
	prev := r.sniffer.Swap(s)
	if prev != nil && prev != s {
		prev.SetProgramStatusQueryHandler(nil)
	}
	if s != nil {
		s.SetProgramStatusQueryHandler(r.replyOSC7501SupportAsync)
	}
}

// WriteControlReply 向当前活跃底层 PTY 写回终端协议探针应答（如 OSC 7501 能力确认），
// 与用户输入通过 writeMu 串行化防止字节交错，且不受只读锁阻断。
func (r *ReconnectableConn) WriteControlReply(p []byte) error {
	if r == nil || len(p) == 0 {
		return nil
	}
	r.mu.Lock()
	if r.closed || r.state != reconnectStateRunning || r.curConn == nil {
		r.mu.Unlock()
		return nil
	}
	cur := r.curConn
	r.mu.Unlock()

	r.writeMu.Lock()
	if control, ok := cur.(interface{ WriteControlReply([]byte) error }); ok {
		err := control.WriteControlReply(p)
		r.writeMu.Unlock()
		return err
	}
	_, err := WriteAllChunked(cur, p, DefaultPTYWriteChunkBytes)
	r.writeMu.Unlock()
	return err
}

func (r *ReconnectableConn) replyOSC7501SupportAsync() {
	if r == nil || !r.osc7501ReplyBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer r.osc7501ReplyBusy.Store(false)
		_ = r.WriteControlReply(OSC7501SupportReply)
	}()
}

// SetDebugTap 绑定（或传入 nil 解绑）双向 VT 原始字节流调试分屏管道。
func (r *ReconnectableConn) SetDebugTap(tap *DebugTapPipe) {
	if r == nil {
		return
	}
	r.debugTap.Store(tap)
}

// SetStreamLogger 绑定（或传入 nil 解绑）零丢行流式日志写入器；
// 锁外等待旧 Writer 全部在途 Write 返回，确保解绑返回后不再有并发写入旧 Writer 且避免 AB-BA 锁反转。
func (r *ReconnectableConn) SetStreamLogger(w io.Writer) {
	if r == nil {
		return
	}
	var next *streamLoggerBinding
	if w != nil {
		next = &streamLoggerBinding{writer: w}
	}
	r.logSetMu.Lock()
	defer r.logSetMu.Unlock()

	r.logMu.Lock()
	prev := r.streamLogger
	r.streamLogger = next
	r.hasLogger.Store(next != nil)
	r.logMu.Unlock()

	if prev != nil {
		prev.wg.Wait()
	}
}

// SetOutputWatcher 绑定（或传入 nil 解绑）主输出监控钩子（用于内部 Bracketed Paste 等系统级状态追踪）。
func (r *ReconnectableConn) SetOutputWatcher(fn func([]byte)) {
	if r == nil {
		return
	}
	if fn == nil {
		r.outputWatcher.Store(nil)
		return
	}
	r.outputWatcher.Store(&outputWatcherBox{fn: fn})
}

// AddOutputWatcher 注册独立命名的附加输出观察者（写时复制、读路径无锁），绝不覆盖内部主 watcher。
func (r *ReconnectableConn) AddOutputWatcher(id string, fn func([]byte)) {
	if r == nil || id == "" {
		return
	}
	if fn == nil {
		r.RemoveOutputWatcher(id)
		return
	}
	r.extraWatchMu.Lock()
	defer r.extraWatchMu.Unlock()
	var next []namedOutputWatcher
	if cur := r.extraWatchers.Load(); cur != nil {
		next = make([]namedOutputWatcher, 0, len(*cur)+1)
		replaced := false
		for _, item := range *cur {
			if item.id == id {
				next = append(next, namedOutputWatcher{id: id, fn: fn})
				replaced = true
			} else {
				next = append(next, item)
			}
		}
		if !replaced {
			next = append(next, namedOutputWatcher{id: id, fn: fn})
		}
	} else {
		next = []namedOutputWatcher{{id: id, fn: fn}}
	}
	r.extraWatchers.Store(&next)
}

// RemoveOutputWatcher 按 ID 移除附加输出观察者，不影响其他观察者或主 outputWatcher。
func (r *ReconnectableConn) RemoveOutputWatcher(id string) {
	if r == nil || id == "" {
		return
	}
	r.extraWatchMu.Lock()
	defer r.extraWatchMu.Unlock()
	cur := r.extraWatchers.Load()
	if cur == nil || len(*cur) == 0 {
		return
	}
	next := make([]namedOutputWatcher, 0, len(*cur))
	for _, item := range *cur {
		if item.id != id {
			next = append(next, item)
		}
	}
	if len(next) == 0 {
		r.extraWatchers.Store(nil)
		return
	}
	r.extraWatchers.Store(&next)
}

// SetKeepAlive 动态控制底层进程退出时是否保持连接等待重启。
func (r *ReconnectableConn) SetKeepAlive(enabled bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.keepAlive = enabled
	shouldWake := !enabled && r.state == reconnectStateExited
	if shouldWake {
		r.eofReached = true
	}
	r.mu.Unlock()
	if shouldWake {
		r.wakeReader()
	}
}

// IsExited 返回当前底层进程是否已退出并处于等待重启态。
func (r *ReconnectableConn) IsExited() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	exited := r.state == reconnectStateExited
	r.mu.Unlock()
	return exited
}

// IsClosed 返回连接是否已显式关闭。
func (r *ReconnectableConn) IsClosed() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	return closed
}

// LastExitCode 返回最近一次底层进程退出的退出码及是否存在记录。
func (r *ReconnectableConn) LastExitCode() (int, bool) {
	if r == nil {
		return 0, false
	}
	r.mu.Lock()
	code, ok := r.lastExitCode, r.hasLastExit
	r.mu.Unlock()
	return code, ok
}

func (r *ReconnectableConn) markReaderDone() {
	r.readerDoneOne.Do(func() {
		close(r.readerDoneCh)
	})
}

func (r *ReconnectableConn) stopReadPump() {
	if r.pump != nil {
		r.pump.stop()
		r.pump = nil
	}
	r.pumpPending = nil
	r.pumpPendBuf = nil
	r.pumpPendErr = nil
	r.pumpPendConn = nil
	r.pumpPendExitF = nil
}

func (r *ReconnectableConn) drainPendingFrontendResize() {
	for {
		select {
		case req := <-r.feResizeReqCh:
			req.done <- r.executeFrontendAndPTYResize(req)
		default:
			return
		}
	}
}

// Read 向前端 mygo 连续供应终端输出流：
//   - 优先排空注入缓冲（退出横幅或热重启 DECSTR 清理序列）；
//   - 绑定 FrontendTerminalResizer 后，在本协程内原子处理缩放请求，确保零字节交错与零回滚历史断层；
//   - 底层连接退出时在保活模式下绝不返回 EOF，阻塞等待 Restart() 或 Close()；
//   - 每次读取的真实 PTY 字节同步经过已启用的旁路钩子（Sniffer / DebugTap / StreamLogger / OutputWatcher）。
func (r *ReconnectableConn) Read(p []byte) (int, error) {
	if r == nil {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	r.readerStarted.Store(true)

	for {
		r.drainPendingFrontendResize()

		if len(r.pumpPending) > 0 {
			n := copy(p, r.pumpPending)
			r.pumpPending = r.pumpPending[n:]
			if len(r.pumpPending) == 0 {
				buf := r.pumpPendBuf
				pendErr := r.pumpPendErr
				pendGen := r.pumpPendGen
				pendConn := r.pumpPendConn
				pendExit := r.pumpPendExitF
				r.pumpPendBuf = nil
				r.pumpPendErr = nil
				r.pumpPendConn = nil
				r.pumpPendExitF = nil
				if r.pump != nil && buf != nil {
					select {
					case r.pump.recycle <- buf:
					default:
					}
				}
				r.dispatchReadHooks(p[:n])
				if pendErr != nil {
					r.stopReadPump()
					r.processExitTransition(pendGen, pendConn, pendExit)
				}
				return n, nil
			}
			r.dispatchReadHooks(p[:n])
			return n, nil
		}

		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			r.stopReadPump()
			r.markReaderDone()
			return 0, io.EOF
		}
		if len(r.injectedBuf) > 0 {
			n := copy(p, r.injectedBuf)
			r.injectedBuf = r.injectedBuf[n:]
			if len(r.injectedBuf) == 0 {
				r.injectedBuf = nil
			}
			r.mu.Unlock()
			return n, nil
		}
		if r.eofReached {
			r.mu.Unlock()
			r.stopReadPump()
			r.markReaderDone()
			return 0, io.EOF
		}
		state := r.state
		cur := r.curConn
		exitFn := r.curExitFn
		gen := r.generation
		r.mu.Unlock()

		switch state {
		case reconnectStateInit:
			if r.waitInitialResizeIfNeeded() {
				r.stopReadPump()
				r.markReaderDone()
				return 0, io.EOF
			}
			if err := r.ensureInitialStarted(); err != nil {
				r.mu.Lock()
				closedOrEOF := r.closed || r.eofReached
				r.mu.Unlock()
				if closedOrEOF {
					r.stopReadPump()
					r.markReaderDone()
					return 0, io.EOF
				}
			}
			continue

		case reconnectStateExited:
			r.stopReadPump()
			select {
			case req := <-r.feResizeReqCh:
				req.done <- r.executeFrontendAndPTYResize(req)
				continue
			case <-r.wakeCh:
				continue
			case <-r.closeCh:
				r.markReaderDone()
				return 0, io.EOF
			}

		case reconnectStateClosed:
			r.stopReadPump()
			r.markReaderDone()
			return 0, io.EOF

		case reconnectStateRunning:
			if cur == nil {
				r.stopReadPump()
				if r.processExitTransition(gen, nil, exitFn) {
					r.markReaderDone()
					return 0, io.EOF
				}
				continue
			}
			if r.frontendResizer.Load() == nil {
				r.stopReadPump()
				n, err := cur.Read(p)
				if n > 0 {
					r.dispatchReadHooks(p[:n])
					if err != nil {
						r.processExitTransition(gen, cur, exitFn)
					}
					return n, nil
				}
				if err != nil {
					if r.processExitTransition(gen, cur, exitFn) {
						r.markReaderDone()
						return 0, io.EOF
					}
					continue
				}
				continue
			}

			if r.pump == nil || r.pump.conn != cur || r.pump.gen != gen {
				r.stopReadPump()
				r.pump = startConnReadPump(cur, gen, r.closeCh)
			}
			pump := r.pump
			select {
			case req := <-r.feResizeReqCh:
				req.done <- r.executeFrontendAndPTYResize(req)
				continue
			case <-r.wakeCh:
				continue
			case <-r.closeCh:
				r.stopReadPump()
				r.markReaderDone()
				return 0, io.EOF
			case item, ok := <-pump.ch:
				r.drainPendingFrontendResize()
				if !ok {

					r.stopReadPump()
					if r.processExitTransition(gen, cur, exitFn) {
						r.markReaderDone()
						return 0, io.EOF
					}
					continue
				}
				if len(item.data) > 0 {
					data := item.data
					bufToRecycle := item.buf
					n := copy(p, data)
					if n < len(data) {
						r.pumpPending = data[n:]
						r.pumpPendBuf = bufToRecycle
						r.pumpPendErr = item.err
						r.pumpPendGen = gen
						r.pumpPendConn = cur
						r.pumpPendExitF = exitFn
						r.dispatchReadHooks(p[:n])
						return n, nil
					}
					if bufToRecycle != nil {
						select {
						case pump.recycle <- bufToRecycle:
						default:
						}
					}
					r.dispatchReadHooks(p[:n])
					if item.err != nil {
						r.stopReadPump()
						r.processExitTransition(gen, cur, exitFn)
					}
					return n, nil
				}
				if item.err != nil {
					r.stopReadPump()
					if r.processExitTransition(gen, cur, exitFn) {
						r.markReaderDone()
						return 0, io.EOF
					}
					continue
				}
			}
		}
	}
}

// Write 将前端输入写入底层 PTY：
//   - 首先拦截内部光标探针（\x1b[row;colR）应答，避免泄漏到 PTY 或触发只读提示；
//   - 若处于只读模式，立即丢弃写入并触发 OnReadOnlyBlocked 回调；
//   - 若处于进程退出后的保活等待态，静默丢弃按键避免前端误判连接损坏；
//   - 写入成功后零阻塞镜像至 DebugTapPipe。
func (r *ReconnectableConn) Write(p []byte) (int, error) {
	if r == nil {
		return 0, io.ErrClosedPipe
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	state := r.state
	cur := r.curConn
	onBlocked := r.onReadOnlyBlocked
	r.mu.Unlock()

	if r.readOnly.Load() {
		if onBlocked != nil {
			onBlocked()
		}
		return len(p), nil
	}

	if state == reconnectStateInit {
		if err := r.ensureInitialStarted(); err != nil {
			r.mu.Lock()
			closed := r.closed
			r.mu.Unlock()
			if closed {
				return 0, io.ErrClosedPipe
			}
			return len(p), nil
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return 0, io.ErrClosedPipe
		}
		state = r.state
		cur = r.curConn
		r.mu.Unlock()
	}

	if state == reconnectStateExited || cur == nil {
		// 进程已退出、保活等待 Restart 期间静默丢弃按键，保持 mygo 终端视图存活。
		return len(p), nil
	}

	r.writeMu.Lock()
	if len(p) > 0 {
		r.inputVersion.Add(1)
	}
	n, err := cur.Write(p)
	r.writeMu.Unlock()
	if n > 0 {
		if tap := r.debugTap.Load(); tap != nil {
			tap.RecordInput(p[:n])
		}
	}
	return n, err
}

// Resize 记录最新终端行列尺寸并同步透传给当前活跃的底层连接（重启时自动按最新尺寸拉起）。
func (r *ReconnectableConn) Resize(cols, rows int) error {
	if r == nil {
		return nil
	}
	if r.frontendResizer.Load() != nil {
		return r.ResizePixels(cols, rows, 0, 0)
	}
	nextCols := max(1, cols)
	nextRows := max(1, rows)

	r.mu.Lock()
	waitInit := r.state == reconnectStateInit && r.waitForResize > 0
	if !waitInit || (nextCols >= 10 && nextRows >= 2) {
		r.cols = nextCols
		r.rows = nextRows
	}
	shouldWakeResize := waitInit && !r.initialResized && nextCols >= 10 && nextRows >= 2
	if shouldWakeResize {
		r.initialResized = true
	}
	cur := r.curConn
	closed := r.closed
	r.mu.Unlock()

	if shouldWakeResize {
		select {
		case r.resizeCh <- struct{}{}:
		default:
		}
	}

	if closed || cur == nil {
		return nil
	}
	if resizer, ok := cur.(interface{ Resize(int, int) error }); ok {
		return resizer.Resize(nextCols, nextRows)
	}
	return nil
}

// ResizePixels 实现 MyGo Options.ResizeByConn 协同缩放接口：
// 绑定 FrontendTerminalResizer 后，将缩放请求投递至 Read 协程原子执行「前端无拉回缩放 + 底层 ConPTY 缩放」。
func (r *ReconnectableConn) ResizePixels(cols, rows, cellWidth, cellHeight int) error {
	if r == nil {
		return nil
	}
	if r.frontendResizer.Load() == nil {
		r.mu.Lock()
		r.feCellW, r.feCellH = cellWidth, cellHeight
		r.mu.Unlock()
		return r.Resize(cols, rows)
	}
	req := feResizeReq{
		cols:  max(1, cols),
		rows:  max(1, rows),
		cellW: cellWidth,
		cellH: cellHeight,
		done:  make(chan error, 1),
	}
	if !r.readerStarted.Load() {
		return r.executeFrontendAndPTYResize(req)
	}
	select {
	case r.feResizeReqCh <- req:
		select {
		case err := <-req.done:
			return err
		case <-r.readerDoneCh:
			return nil
		case <-r.closeCh:
			return nil
		}
	case <-r.readerDoneCh:
		return r.executeFrontendAndPTYResize(req)
	case <-r.closeCh:
		return nil
	}
}

func (r *ReconnectableConn) executeFrontendAndPTYResize(req feResizeReq) error {
	nextCols := max(1, req.cols)
	nextRows := max(1, req.rows)
	cellW, cellH := req.cellW, req.cellH

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	waitInit := r.state == reconnectStateInit && r.waitForResize > 0
	if !waitInit || (nextCols >= 10 && nextRows >= 2) {
		r.cols = nextCols
		r.rows = nextRows
	}
	if waitInit && !r.initialResized && nextCols >= 10 && nextRows >= 2 {
		r.initialResized = true
	}
	cur := r.curConn
	r.mu.Unlock()

	if feBox := r.frontendResizer.Load(); feBox != nil && feBox.fe != nil {
		feBox.fe.ResizePixels(nextCols, nextRows, cellW, cellH)
		r.mu.Lock()
		r.feCols, r.feRows = nextCols, nextRows
		r.feCellW, r.feCellH = cellW, cellH
		r.mu.Unlock()
	}

	if cur != nil {
		if resizer, ok := cur.(interface{ Resize(int, int) error }); ok {
			return resizer.Resize(nextCols, nextRows)
		}
	}
	return nil
}

// ClearConsole 透传清屏同步请求到底层 ConPTY（若底层支持 ClearConsole）。
func (r *ReconnectableConn) ClearConsole() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	cur := r.curConn
	closed := r.closed
	r.mu.Unlock()

	if closed || cur == nil {
		return nil
	}
	if clearer, ok := cur.(interface{ ClearConsole() error }); ok {
		return clearer.ClearConsole()
	}
	return nil
}

// Restart 热重启底层 PTY 会话：
//   - 使用最新记录的 (cols, rows) 调用 spawnFn 启动全新底层连接；
//   - 向输出流注入 DECSTR 与脏模式清理序列（保留全部滚动缓冲历史）；
//   - 无缝切换当前活跃连接并唤醒阻塞中的 Read() 续读（若此前仍在运行则平滑替换旧连接且不误报退出横幅）。
func (r *ReconnectableConn) Restart() error {
	if r == nil {
		return ErrReconnectConnClosed
	}
	r.restartMu.Lock()
	defer r.restartMu.Unlock()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrReconnectConnClosed
	}
	spawnFn := r.spawnFn
	cols, rows := r.cols, r.rows
	r.mu.Unlock()

	if spawnFn == nil {
		return ErrNoSpawnFunc
	}

	newConn, newExitFn, err := spawnFn(cols, rows)
	if err != nil {
		return err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		if newConn != nil {
			_ = newConn.Close()
		}
		return ErrReconnectConnClosed
	}
	oldConn := r.curConn
	r.curConn = newConn
	r.curExitFn = newExitFn
	r.generation++
	r.state = reconnectStateRunning
	r.eofReached = false
	r.injectedBuf = append(r.injectedBuf, HotSwapResetSequence...)
	needResize := r.cols != cols || r.rows != rows
	targetCols, targetRows := r.cols, r.rows
	r.mu.Unlock()

	if oldConn != nil {
		_ = oldConn.Close()
	}
	if needResize && newConn != nil {
		if resizer, ok := newConn.(interface{ Resize(int, int) error }); ok {
			_ = resizer.Resize(targetCols, targetRows)
		}
	}
	r.wakeReader()
	return nil
}

// Close 幂等关闭连接与当前底层 PTY，并立即唤醒所有阻塞中的 Read() 返回 io.EOF（零泄漏）。
func (r *ReconnectableConn) Close() error {
	if r == nil {
		return nil
	}
	var closeErr error
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.state = reconnectStateClosed
		r.eofReached = true
		cur := r.curConn
		r.curConn = nil
		r.curExitFn = nil
		close(r.closeCh)
		r.mu.Unlock()

		if cur != nil {
			closeErr = cur.Close()
		}
	})
	return closeErr
}

func (r *ReconnectableConn) waitInitialResizeIfNeeded() bool {
	r.mu.Lock()
	wait := r.waitForResize
	need := wait > 0 && r.state == reconnectStateInit && !r.initialResized && !r.closed && !r.eofReached
	r.mu.Unlock()
	if !need {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case req := <-r.feResizeReqCh:
			req.done <- r.executeFrontendAndPTYResize(req)
			r.mu.Lock()
			done := r.initialResized || r.closed || r.eofReached
			closed := r.closed || r.eofReached
			r.mu.Unlock()
			if done {
				return closed
			}
		case <-r.resizeCh:
			return false
		case <-r.wakeCh:
			return false
		case <-r.closeCh:
			return true
		case <-timer.C:
			r.mu.Lock()
			r.initialResized = true
			r.mu.Unlock()
			return false
		}
	}
}

func (r *ReconnectableConn) ensureInitialStarted() error {
	r.restartMu.Lock()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.restartMu.Unlock()
		return ErrReconnectConnClosed
	}
	if r.state != reconnectStateInit {
		r.mu.Unlock()
		r.restartMu.Unlock()
		return nil
	}
	spawnFn := r.spawnFn
	cols, rows := r.cols, r.rows
	keepAlive := r.keepAlive
	fmtBanner := r.formatExitBanner
	onExit := r.onProcessExit
	r.mu.Unlock()

	if spawnFn == nil {
		r.mu.Lock()
		r.eofReached = true
		r.state = reconnectStateClosed
		r.mu.Unlock()
		r.restartMu.Unlock()
		return ErrNoSpawnFunc
	}

	newConn, newExitFn, err := spawnFn(cols, rows)
	if err != nil {
		if !keepAlive {
			r.mu.Lock()
			r.lastExitCode = -1
			r.hasLastExit = true
			r.eofReached = true
			r.mu.Unlock()
			r.restartMu.Unlock()
			if onExit != nil {
				onExit(-1)
			}
			return err
		}
		r.mu.Lock()
		r.lastExitCode = -1
		r.hasLastExit = true
		r.state = reconnectStateExited
		gen := r.generation
		r.mu.Unlock()
		r.restartMu.Unlock()

		banner := ""
		if fmtBanner != nil {
			banner = fmtBanner(-1)
		}
		if onExit != nil {
			onExit(-1)
		}
		if banner != "" {
			r.mu.Lock()
			appended := false
			if !r.closed && r.generation == gen && r.state == reconnectStateExited {
				r.injectedBuf = append(r.injectedBuf, banner...)
				appended = true
			}
			r.mu.Unlock()
			if appended {
				r.wakeReader()
			}
		}
		return err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.restartMu.Unlock()
		if newConn != nil {
			_ = newConn.Close()
		}
		return ErrReconnectConnClosed
	}
	r.curConn = newConn
	r.curExitFn = newExitFn
	r.generation++
	r.state = reconnectStateRunning
	needResize := r.cols != cols || r.rows != rows
	targetCols, targetRows := r.cols, r.rows
	r.mu.Unlock()
	r.restartMu.Unlock()

	if needResize && newConn != nil {
		if resizer, ok := newConn.(interface{ Resize(int, int) error }); ok {
			_ = resizer.Resize(targetCols, targetRows)
		}
	}
	return nil
}

// processExitTransition 处理底层 Read 结束，返回 true 表示调用方应向前端返回 io.EOF。
func (r *ReconnectableConn) processExitTransition(gen uint64, exitedConn io.ReadWriteCloser, exitFn func() int) bool {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return true
	}
	if r.generation != gen {
		// 已被并发 Restart() 平滑替换为新会话，直接续读新连接，不触发退出横幅。
		r.mu.Unlock()
		return false
	}
	keepAlive := r.keepAlive
	fmtBanner := r.formatExitBanner
	onExit := r.onProcessExit
	if r.curConn == exitedConn {
		r.curConn = nil
		r.curExitFn = nil
	}
	r.mu.Unlock()

	if exitedConn != nil {
		_ = exitedConn.Close()
	}

	exitCode := 0
	if exitFn != nil {
		exitCode = exitFn()
	}

	r.mu.Lock()
	r.lastExitCode = exitCode
	r.hasLastExit = true
	if !keepAlive {
		r.eofReached = true
		r.mu.Unlock()
		if onExit != nil {
			onExit(exitCode)
		}
		return true
	}
	r.mu.Unlock()

	banner := ""
	if fmtBanner != nil {
		banner = fmtBanner(exitCode)
	}
	if onExit != nil {
		onExit(exitCode)
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return true
	}
	// OnProcessExit 回调内部可能同步触发了 Restart()，通过 generation 校验避免覆盖新会话状态。
	if r.generation != gen {
		r.mu.Unlock()
		return false
	}
	r.state = reconnectStateExited
	if banner != "" {
		r.injectedBuf = append(r.injectedBuf, banner...)
	}
	r.mu.Unlock()
	return false
}

func (r *ReconnectableConn) dispatchReadHooks(chunk []byte) {
	if sniffer := r.sniffer.Load(); sniffer != nil {
		sniffer.Feed(chunk)
	}
	if tap := r.debugTap.Load(); tap != nil {
		tap.RecordOutput(chunk)
	}
	if r.hasLogger.Load() {
		r.logMu.Lock()
		binding := r.streamLogger
		if binding != nil {
			binding.wg.Add(1)
		}
		r.logMu.Unlock()
		if binding != nil {
			_, _ = binding.writer.Write(chunk)
			binding.wg.Done()
		}
	}
	if box := r.outputWatcher.Load(); box != nil && box.fn != nil {
		box.fn(chunk)
	}
	if extras := r.extraWatchers.Load(); extras != nil {
		for _, w := range *extras {
			if w.fn != nil {
				w.fn(chunk)
			}
		}
	}
}

func (r *ReconnectableConn) wakeReader() {
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

// InputGeneration is zero while disconnected, starting or read-only.
func (r *ReconnectableConn) InputGeneration() uint64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.state != reconnectStateRunning || r.curConn == nil || r.readOnly.Load() {
		return 0
	}
	return r.generation
}

func (r *ReconnectableConn) InputVersion() uint64 { return r.inputVersion.Load() }

// WriteHistory binds a unicast write to the original PTY, even across a hot restart.
func (r *ReconnectableConn) WriteHistory(generation uint64, prepare func() []byte) bool {
	if r == nil || generation == 0 {
		return false
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	r.mu.Lock()
	if r.closed || r.state != reconnectStateRunning || r.curConn == nil || r.generation != generation || r.readOnly.Load() {
		r.mu.Unlock()
		return false
	}
	cur := r.curConn
	r.mu.Unlock()
	data := prepare()
	if len(data) == 0 || r.InputGeneration() != generation {
		return false
	}
	r.inputVersion.Add(1)
	n, err := cur.Write(data)
	return err == nil && n == len(data)
}
