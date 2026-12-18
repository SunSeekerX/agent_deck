//go:build !windows

package assistant

import (
	"fmt"
	"io"
	"os/exec"
	"sync"
	"syscall"
)

func cancelStdioFileIO(any) {}

type mcpStdioProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	mu         sync.Mutex
	pgid       int
	terminated bool
}

// startMCPStdioProcess starts an MCP stdio child in its own process group so termination reaps the full tree.
func startMCPStdioProcess(cmdName string, args []string, env []string, stderrWriter io.Writer) (*mcpStdioProcess, error) {
	cmd := exec.Command(cmdName, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stderrWriter != nil {
		cmd.Stderr = stderrWriter
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdio stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("mcp stdio stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, err)
	}

	pgid := 0
	if cmd.Process != nil {
		pgid = cmd.Process.Pid
	}
	return &mcpStdioProcess{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		pgid:   pgid,
	}, nil
}

func (p *mcpStdioProcess) pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *mcpStdioProcess) wait() error {
	if p == nil || p.cmd == nil {
		return nil
	}
	return p.cmd.Wait()
}

func (p *mcpStdioProcess) terminate() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.terminated {
		p.mu.Unlock()
		return
	}
	p.terminated = true
	pgid := p.pgid
	p.mu.Unlock()

	if pgid <= 0 && p.cmd != nil && p.cmd.Process != nil {
		pgid = p.cmd.Process.Pid
	}
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *mcpStdioProcess) close() {}

func mcpProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
