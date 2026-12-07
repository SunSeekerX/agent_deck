//go:build windows

package termemu

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"agent_deck/internal/core/env"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

// LocalShellOptions 描述本地 Windows 或 WSL ConPTY 终端的启动参数
type LocalShellOptions struct {
	WorkDir string
	Command string
	Profile string // auto | pwsh | powershell | cmd | wsl
	Env     envscan.Environment
	Cols    int
	Rows    int
}

// ConPTYStream 使用纯 Go Windows ConPTY（零 CGO，优先加载现代 conpty.dll + OpenConsole.exe）
// 承载本地 PowerShell / CMD / WSL 终端。
type ConPTYStream struct {
	cpty         *termkit.ConPTY
	proc         windows.Handle
	pid          int
	outFilter    termkit.ConPTYOutputFilter
	readOverflow []byte
	mu           sync.Mutex
	closed       bool
}

// OpenLocalStream 启动本地 Windows 或 WSL ConPTY 会话
func OpenLocalStream(opts LocalShellOptions) (*ConPTYStream, error) {
	cols, rows := opts.Cols, opts.Rows
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}

	cp, err := termkit.OpenConPTY(cols, rows)
	if err != nil {
		return nil, i18n.NewError("t_err_term_conpty_create_failed", "Failed to create Windows ConPTY", nil, err)
	}

	exePath, args, dir := buildLocalShellCommand(opts)
	env := append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	pid, handle, err := cp.Spawn(exePath, args, dir, env)
	if err != nil {
		_ = cp.Close()
		return nil, i18n.NewError("t_err_term_spawn_local_failed", "Failed to start local terminal process {exe}", i18n.Args{"exe": exePath}, err)
	}

	return &ConPTYStream{
		cpty: cp,
		proc: handle,
		pid:  pid,
	}, nil
}

func buildLocalShellCommand(opts LocalShellOptions) (exePath string, args []string, dir string) {
	workDir := strings.TrimSpace(opts.WorkDir)
	command := strings.TrimSpace(opts.Command)
	profile := strings.ToLower(strings.TrimSpace(opts.Profile))

	isWSL := profile == "wsl" || opts.Env.Kind == envscan.KindWSL || envscan.IsWSLPath(workDir)
	if isWSL {
		wslExe := "wsl.exe"
		if p, err := exec.LookPath("wsl.exe"); err == nil {
			wslExe = p
		}
		wslArgs := []string{wslExe}
		distro := strings.TrimSpace(opts.Env.Distro)
		unixDir := ""
		if d, u, ok := envscan.ToWSLUnixPath(workDir); ok {
			if distro == "" {
				distro = d
			}
			unixDir = u
		} else if strings.HasPrefix(workDir, "/") {
			unixDir = workDir
		} else if d, u, ok := envscan.ToWSLUnixPath(opts.Env.HomeDir); ok {
			if distro == "" {
				distro = d
			}
			unixDir = u
		}
		if distro != "" {
			wslArgs = append(wslArgs, "-d", distro)
		}
		if unixDir != "" {
			wslArgs = append(wslArgs, "--cd", unixDir)
		}
		if command != "" {
			wslArgs = append(wslArgs, "--", "bash", "-lic", command+"; exec ${SHELL:-/bin/bash} -l")
		}
		return wslExe, wslArgs, ""
	}

	if workDir != "" {
		if info, err := os.Stat(workDir); err == nil {
			if info.IsDir() {
				dir = workDir
			} else {
				dir = filepath.Dir(workDir)
			}
		}
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}

	if profile == "cmd" {
		cmdExe := "cmd.exe"
		if p, err := exec.LookPath("cmd.exe"); err == nil {
			cmdExe = p
		}
		if command != "" {
			return cmdExe, []string{cmdExe, "/K", command}, dir
		}
		return cmdExe, []string{cmdExe}, dir
	}

	shellExe := ""
	if profile != "powershell" {
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			shellExe = p
		}
	}
	if shellExe == "" {
		if p, err := exec.LookPath("powershell.exe"); err == nil {
			shellExe = p
		} else {
			shellExe = "powershell.exe"
		}
	}

	psArgs := []string{shellExe, "-NoLogo"}
	if command != "" {
		psArgs = append(psArgs, "-NoExit", "-Command", command)
	}
	return shellExe, psArgs, dir
}

func (c *ConPTYStream) Read(p []byte) (int, error) {
	if len(c.readOverflow) > 0 {
		n := copy(p, c.readOverflow)
		c.readOverflow = c.readOverflow[n:]
		return n, nil
	}
	for {
		n, err := c.cpty.Read(p)
		if n > 0 {
			filtered := c.outFilter.Filter(p[:n])
			if len(filtered) == 0 {
				if err != nil {
					return 0, err
				}
				continue
			}
			copied := copy(p, filtered)
			if copied < len(filtered) {
				c.readOverflow = append(c.readOverflow[:0], filtered[copied:]...)
			}
			return copied, err
		}
		return 0, err
	}
}

func (c *ConPTYStream) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, i18n.NewError("t_err_term_local_closed", "Local terminal is closed", nil, nil)
	}
	return c.cpty.Write(p)
}

func (c *ConPTYStream) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.cpty == nil {
		return nil
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return c.cpty.Resize(cols, rows)
}

func (c *ConPTYStream) Wait() error {
	if c.proc == 0 {
		return nil
	}
	_, err := windows.WaitForSingleObject(c.proc, windows.INFINITE)
	return err
}

func (c *ConPTYStream) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	proc := c.proc
	c.proc = 0
	c.mu.Unlock()

	if proc != 0 {
		_ = windows.TerminateProcess(proc, 0)
		_ = windows.CloseHandle(proc)
	}
	if c.cpty != nil {
		return c.cpty.Close()
	}
	return nil
}
