//go:build windows

package ui

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"golang.org/x/sys/windows"
)

type previewPTY struct {
	mu           sync.Mutex
	startOnce    sync.Once
	closeOnce    sync.Once
	pty          *termkit.ConPTY
	process      windows.Handle
	pid          int
	opts         terminal.Options
	replaceEnv   bool
	preview      *terminalOutputPreview
	onWrite      func([]byte)
	cleanupSeed  func()
	outFilter    termkit.ConPTYOutputFilter
	readOverflow []byte
	closed       bool
	cols, rows   int
	err          error
	errOutput    *strings.Reader
	code         atomic.Int32
	done         chan struct{}
}

var createPreviewPTY = termkit.OpenConPTY

func (c *previewPTY) start() {
	c.startOnce.Do(func() {
		c.mu.Lock()
		closed, cols, rows := c.closed, c.cols, c.rows
		c.mu.Unlock()
		if closed {
			c.err = io.EOF
			close(c.done)
			return
		}
		if len(c.opts.Command) == 0 {
			c.err = io.EOF
			close(c.done)
			return
		}
		program, err := exec.LookPath(c.opts.Command[0])
		if err != nil {
			c.err = err
			close(c.done)
			return
		}
		pty, err := createPreviewPTY(cols, rows)
		if err != nil {
			c.err = err
			close(c.done)
			return
		}
		var env []string
		if c.replaceEnv && len(c.opts.Env) > 0 {
			env = ensureTermColorEnv(c.opts.Env)
		} else {
			env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
			env = append(env, c.opts.Env...)
		}
		pid, hProc, err := pty.Spawn(program, c.opts.Command, c.opts.Dir, env)
		if err != nil {
			_ = pty.Close()
			c.err = err
			close(c.done)
			return
		}
		c.mu.Lock()
		c.pty = pty
		c.process = hProc
		c.pid = pid
		closed = c.closed
		if !closed && (cols != c.cols || rows != c.rows) {
			_ = pty.Resize(c.cols, c.rows)
		}
		c.mu.Unlock()
		if closed {
			c.closePTY(pty)
		}
		go func() {
			_, _ = windows.WaitForSingleObject(hProc, windows.INFINITE)
			var code uint32
			if windows.GetExitCodeProcess(hProc, &code) == nil {
				c.code.Store(int32(code))
			}
			c.mu.Lock()
			_ = windows.CloseHandle(hProc)
			c.process = 0
			c.pid = 0
			c.mu.Unlock()
			close(c.done)
			// 保留短暂排空窗口，之后关闭本任务 PTY，不能让子进程继承的管道无限挂住读取。
			time.Sleep(100 * time.Millisecond)
			_ = c.Close()
		}()
	})
}

func (c *previewPTY) Read(b []byte) (int, error) {
	c.start()
	if c.err != nil {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return 0, io.EOF
		}
		if c.errOutput == nil {
			c.errOutput = strings.NewReader("\r\n\x1b[31m" + c.err.Error() + "\x1b[0m\r\n")
		}
		n, err := c.errOutput.Read(b)
		c.mu.Unlock()
		if n > 0 && c.preview != nil {
			c.preview.Write(b[:n])
		}
		return n, err
	}
	if len(c.readOverflow) > 0 {
		n := copy(b, c.readOverflow)
		copy(c.readOverflow, c.readOverflow[n:])
		c.readOverflow = c.readOverflow[:len(c.readOverflow)-n]
		if n > 0 && c.preview != nil {
			c.preview.Write(b[:n])
		}
		return n, nil
	}
	for {
		n, err := c.pty.Read(b)
		if n > 0 {
			filtered := c.outFilter.Filter(b[:n])
			if len(filtered) == 0 {
				if err != nil {
					return 0, err
				}
				continue
			}
			copied := copy(b, filtered)
			if copied < len(filtered) {
				c.readOverflow = append(c.readOverflow[:0], filtered[copied:]...)
			}
			if c.preview != nil {
				c.preview.Write(b[:copied])
			}
			return copied, err
		}
		return 0, err
	}
}

func (c *previewPTY) rootPID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0
	}
	return c.pid
}

func (c *previewPTY) WriteControlReply(b []byte) error {
	c.start()
	if c.err != nil {
		return c.err
	}
	_, err := termkit.WriteAllChunked(c.pty, b, termkit.DefaultPTYWriteChunkBytes)
	return err
}

func (c *previewPTY) Write(b []byte) (int, error) {
	c.start()
	if c.err != nil {
		return 0, c.err
	}
	if c.onWrite != nil && len(b) > 0 {
		c.onWrite(b)
	}
	return c.pty.Write(b)
}

func (c *previewPTY) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	nextCols, nextRows := max(1, cols), max(1, rows)
	if c.cols == nextCols && c.rows == nextRows {
		return nil
	}
	c.cols, c.rows = nextCols, nextRows
	if c.pty != nil && !c.closed {
		return c.pty.Resize(c.cols, c.rows)
	}
	return nil
}

func (c *previewPTY) Close() error {
	c.closeOnce.Do(func() {
		if c.cleanupSeed != nil {
			c.cleanupSeed()
		}
		c.mu.Lock()
		c.closed = true
		pty := c.pty
		c.mu.Unlock()
		c.closePTY(pty)
	})
	return nil
}

func (c *previewPTY) closePTY(pty *termkit.ConPTY) {
	if pty != nil {
		_ = pty.Close()
		go func() {
			select {
			case <-c.done:
				return
			case <-time.After(2 * time.Second):
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.process != 0 {
				_ = windows.TerminateProcess(c.process, 1)
			}
		}()
	}
}

// ClearConsole 同步清理宿主 ConPTY 控制台缓冲，防止下一帧复原旧行。
func (c *previewPTY) ClearConsole() error {
	c.clearConsole()
	return nil
}

func (c *previewPTY) clearConsole() {
	c.mu.Lock()
	pty := c.pty
	closed := c.closed
	c.mu.Unlock()
	if closed || pty == nil {
		return
	}
	_ = pty.ClearConsole()
}

func attachTerminalManagedConn(opts *terminal.Options, pane *terminalPane, cfg managedConnConfig) {
	if len(opts.Command) == 0 || opts.Conn != nil {
		return
	}
	preview := &terminalOutputPreview{onWrite: cfg.PreviewWriteCounter}
	cmdCopy := append([]string(nil), cfg.Command...)
	if len(cmdCopy) == 0 {
		cmdCopy = append([]string(nil), opts.Command...)
	}
	dir := cfg.Dir
	if dir == "" {
		dir = opts.Dir
	}

	var activeMu sync.Mutex
	var activePTY *previewPTY

	spawnFn := func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
		if pane != nil {
			pane.psPromptReady.Store(false)
			pane.resetPasteModes()
		}
		var env []string
		if cfg.EnvBuilder != nil {
			env = cfg.EnvBuilder()
		} else {
			env = append([]string(nil), opts.Env...)
		}
		pOpts := terminal.Options{
			Command: append([]string(nil), cmdCopy...),
			Dir:     dir,
			Env:     env,
		}
		p := &previewPTY{
			cleanupSeed: pane.currentSeedCleanup(),
			opts:        pOpts,
			replaceEnv:  len(env) > 0,
			preview:     preview,
			onWrite: func(b []byte) {
				if pane != nil && termkit.ShouldClearPromptReadyOnWrite(b) {
					pane.psPromptReady.Store(false)
				}
				if cfg.OnInputWrite != nil && len(b) > 0 {
					activeMu.Lock()
					cur := activePTY
					activeMu.Unlock()
					pid := 0
					if cur != nil {
						pid = cur.rootPID()
					}
					cfg.OnInputWrite(b, pid)
				}
			},
			cols: max(1, cols),
			rows: max(1, rows),
			done: make(chan struct{}),
		}
		p.code.Store(-1)
		p.start()
		if p.err != nil {
			_ = p.Close()
			return nil, nil, p.err
		}
		activeMu.Lock()
		activePTY = p
		activeMu.Unlock()
		return p, func() int {
			if p.cleanupSeed != nil {
				p.cleanupSeed()
			}
			return int(p.code.Load())
		}, nil
	}

	rconn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
		InitialCols:          80,
		InitialRows:          24,
		WaitForInitialResize: 250 * time.Millisecond,
		Spawn:                spawnFn,
		DisableKeepAlive:     cfg.DisableKeepAlive,
		OnProcessExit: func(code int) {
			if cfg.OnProcessExit != nil {
				cfg.OnProcessExit(code)
			}
		},
		FormatExitBanner:  cfg.FormatExitBanner,
		OnReadOnlyBlocked: cfg.OnReadOnlyBlocked,
	})
	if cfg.Sniffer != nil {
		rconn.SetSniffer(cfg.Sniffer)
	}
	rconn.SetOutputWatcher(pane.trackBracketedPaste)

	onExit := opts.OnExit
	onClear := opts.OnClear
	opts.Conn = &broadcastInputConn{
		inner:   rconn,
		targets: cfg.BroadcastTargets,
	}
	// 同上：启用 ResizeByConn 由 ReconnectableConn 原子协调前端无拉回缩放与 ConPTY 缩放，消除放大后历史断层。
	opts.ResizeByConn = true
	// 同上：禁用 MyGo 在 Conn 模式下注入的 zsh 专用 redraw=1 清提示符行为，保留 AgentDeck 自身的 OSC 133 集成。
	opts.ShellIntegration = false
	opts.NoExitMessage = true
	opts.OnClear = func(c terminal.Clear) bool {
		if onClear != nil && onClear(c) {
			return true
		}
		return pane.clearTerminalScreen()
	}
	opts.OnExit = func(code int) {
		if lastCode, ok := rconn.LastExitCode(); ok {
			code = lastCode
		}
		if onExit != nil {
			onExit(code)
		}
	}

	pane.Conn = rconn
	pane.OutputPreview = preview
	pane.ClearConsole = func() {
		_ = rconn.ClearConsole()
	}
	pane.RootPID = func() int {
		activeMu.Lock()
		p := activePTY
		activeMu.Unlock()
		if p == nil {
			return 0
		}
		return p.rootPID()
	}
}
