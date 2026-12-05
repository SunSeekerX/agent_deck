//go:build windows

package ui

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/charmbracelet/x/conpty"
	"github.com/egoist/mygo/plugins/terminal"
	"golang.org/x/sys/windows"
)

type previewPTY struct {
	mu         sync.Mutex
	startOnce  sync.Once
	closeOnce  sync.Once
	pty        *conpty.ConPty
	process    windows.Handle
	opts       terminal.Options
	preview    *terminalOutputPreview
	closed     bool
	cols, rows int
	err        error
	errOutput  *strings.Reader
	code       atomic.Int32
	done       chan struct{}
}

var createPreviewPTY = conpty.New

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
		program, err := exec.LookPath(c.opts.Command[0])
		if err != nil {
			c.err = err
			close(c.done)
			return
		}
		pty, err := createPreviewPTY(cols, rows, 0)
		if err != nil {
			c.err = err
			close(c.done)
			return
		}
		env := append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
		env = append(env, c.opts.Env...)
		_, raw, err := pty.Spawn(program, c.opts.Command, &syscall.ProcAttr{Dir: c.opts.Dir, Env: env})
		if err != nil {
			_ = pty.OutPipe().Close()
			_ = pty.InPipe().Close()
			_ = pty.Close()
			c.err = err
			close(c.done)
			return
		}
		c.mu.Lock()
		c.pty = pty
		c.process = windows.Handle(raw)
		closed = c.closed
		if !closed && (cols != c.cols || rows != c.rows) {
			_ = pty.Resize(c.cols, c.rows)
		}
		c.mu.Unlock()
		if closed {
			c.closePTY(pty)
		}
		go func() {
			h := windows.Handle(raw)
			_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
			var code uint32
			if windows.GetExitCodeProcess(h, &code) == nil {
				c.code.Store(int32(code))
			}
			c.mu.Lock()
			_ = windows.CloseHandle(h)
			c.process = 0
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
		if n > 0 {
			c.preview.Write(b[:n])
		}
		return n, err
	}
	n, err := c.pty.Read(b)
	if n > 0 {
		c.preview.Write(b[:n])
	}
	return n, err
}

func (c *previewPTY) Write(b []byte) (int, error) {
	c.start()
	if c.err != nil {
		return 0, c.err
	}
	return c.pty.Write(b)
}

func (c *previewPTY) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cols, c.rows = max(1, cols), max(1, rows)
	if c.pty != nil && !c.closed {
		return c.pty.Resize(c.cols, c.rows)
	}
	return nil
}

func (c *previewPTY) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		pty := c.pty
		c.mu.Unlock()
		c.closePTY(pty)
	})
	return nil
}

func (c *previewPTY) closePTY(pty *conpty.ConPty) {
	if pty != nil {
		// 关闭伪控制台时保持读协程排空输出，不能先等待正在读取的管道关闭。
		go func() { _ = pty.Close() }()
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

// clearConsole 与 MyGo 原生 ConPTY 相同：Windows 11 24H2 起同步清理宿主控制台，防止下帧复原旧行。
func (c *previewPTY) clearConsole() {
	if windows.RtlGetVersion().BuildNumber < 26100 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.pty == nil {
		return
	}
	h := c.pty.Fd()
	signals := **(**windows.Handle)(unsafe.Pointer(&h))
	var written uint32
	_ = windows.WriteFile(signals, []byte{2, 0}, &written, nil)
}

func attachTerminalOutputPreview(opts *terminal.Options, pane *terminalPane) {
	if len(opts.Command) == 0 || opts.Conn != nil {
		return
	}
	preview := &terminalOutputPreview{}
	conn := &previewPTY{opts: *opts, preview: preview, cols: 80, rows: 24, done: make(chan struct{})}
	conn.code.Store(-1)
	onExit := opts.OnExit
	onClear := opts.OnClear
	opts.Conn, opts.NoExitMessage = conn, true
	opts.OnClear = func(c terminal.Clear) bool {
		if onClear != nil && onClear(c) {
			return true
		}
		return pane.clearTerminalScreen()
	}
	opts.OnExit = func(_ int) {
		if onExit != nil {
			onExit(int(conn.code.Load()))
		}
	}
	pane.OutputPreview = preview
	pane.ClearConsole = conn.clearConsole
}
