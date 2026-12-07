//go:build windows

package ui

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/plugins/terminal"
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
	preview      *terminalOutputPreview
	onWrite      func([]byte)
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
		if len(c.opts.Env) > 0 {
			env = ensureDefaultTermEnv(c.opts.Env)
		} else {
			env = ensureDefaultTermEnv(os.Environ())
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
		c.readOverflow = c.readOverflow[n:]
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

func (c *previewPTY) exitCode() int {
	return int(c.code.Load())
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

// ClearConsole synchronizes host ConPTY clear to prevent stale lines from returning.
func (c *previewPTY) ClearConsole() error {
	c.mu.Lock()
	pty := c.pty
	closed := c.closed
	c.mu.Unlock()
	if closed || pty == nil {
		return nil
	}
	return pty.ClearConsole()
}

func attachTerminalOutputPreview(opts *terminal.Options, pane *embeddedTermPane, cfg embeddedPTYAttachConfig) {
	if opts == nil || len(opts.Command) == 0 || opts.Conn != nil {
		return
	}
	baseOpts := *opts
	baseOpts.Command = append([]string(nil), opts.Command...)
	baseOpts.Env = append([]string(nil), opts.Env...)

	preview := &terminalOutputPreview{}
	sniffer := termkit.NewTerminalStreamSniffer(cfg.StreamCallbacks)
	if cfg.CommandHistory != nil {
		sniffer.SetCommandHistory(cfg.CommandHistory)
	}
	if pane != nil {
		if pane.ScrollbarTracker == nil {
			pane.ScrollbarTracker = termkit.NewScrollbarTracker()
		}
		sniffer.SetScrollbarTracker(pane.ScrollbarTracker)
	}

	var activePTY atomic.Pointer[previewPTY]
	var spawnCount atomic.Int64

	spawnFn := func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
		if pane != nil {
			pane.psPromptReady.Store(false)
		}
		attempt := spawnCount.Add(1)
		runOpts := baseOpts
		runOpts.Command = append([]string(nil), baseOpts.Command...)

		if attempt > 1 {
			if cfg.ReloadEnv {
				runOpts.Env = buildEmbeddedPTYEnv(nil, cfg.SessionGUID, cfg.ProfileID, cfg.ExtraEnv, true)
			}
			if !cfg.IsWSL && cfg.ResolveDir != nil {
				if curDir := strings.TrimSpace(cfg.ResolveDir()); curDir != "" && !strings.HasPrefix(curDir, "/") {
					if info, err := os.Stat(curDir); err == nil && info.IsDir() {
						runOpts.Dir = filepath.Clean(curDir)
					}
				}
			}
			if pane != nil {
				pane.bracketedPaste.Store(false)
			}
		}

		p := &previewPTY{
			opts: runOpts,
			onWrite: func(b []byte) {
				if pane != nil && termkit.ShouldClearPromptReadyOnWrite(b) {
					pane.psPromptReady.Store(false)
				}
			},
			cols: max(1, cols),
			rows: max(1, rows),
			done: make(chan struct{}),
		}
		p.code.Store(-1)
		p.start()
		if p.err != nil {
			return nil, nil, p.err
		}
		activePTY.Store(p)
		return p, p.exitCode, nil
	}

	rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
		InitialCols:       80,
		InitialRows:       24,
		Spawn:             spawnFn,
		DisableKeepAlive:  false,
		OnProcessExit:     cfg.OnProcessExit,
		FormatExitBanner:  cfg.FormatExitBanner,
		OnReadOnlyBlocked: cfg.OnReadOnlyBlocked,
	})
	rc.SetSniffer(sniffer)
	rc.SetOutputWatcher(func(chunk []byte) {
		preview.Write(chunk)
		if pane != nil {
			pane.updateBracketedPasteMode(chunk)
		}
	})

	onClear := opts.OnClear
	opts.Conn = rc
	opts.NoExitMessage = true
	opts.OnClear = func(cl terminal.Clear) bool {
		if onClear != nil && onClear(cl) {
			return true
		}
		return pane.clearTerminalScreen()
	}

	if pane != nil {
		pane.OutputPreview = preview
		pane.ReconnectConn = rc
		pane.Sniffer = sniffer
		pane.ClearConsole = func() {
			_ = rc.ClearConsole()
		}
		pane.RootPID = func() int {
			if cur := activePTY.Load(); cur != nil {
				return cur.rootPID()
			}
			return 0
		}
	}
}
