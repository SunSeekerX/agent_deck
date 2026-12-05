//go:build !windows

package syncmgr

import (
	"os/exec"
	"sync"
	"syscall"
)

type mcpAuditProcTree struct {
	mu     sync.Mutex
	pgid   int
	killed bool
}

// prepareMCPAuditProcess 在非 Windows 平台为探测子进程创建独立进程组，确保清理时可按负 PGID 终止整棵进程树。
func prepareMCPAuditProcess(cmd *exec.Cmd) *mcpAuditProcTree {
	tree := &mcpAuditProcTree{}
	if cmd == nil {
		return tree
	}
	attr := cmd.SysProcAttr
	if attr == nil {
		attr = &syscall.SysProcAttr{}
	}
	attr.Setpgid = true
	cmd.SysProcAttr = attr
	return tree
}

func (p *mcpAuditProcTree) attach(cmd *exec.Cmd) error {
	if p == nil || cmd == nil || cmd.Process == nil {
		return nil
	}
	p.mu.Lock()
	p.pgid = cmd.Process.Pid
	p.mu.Unlock()
	return nil
}

func (p *mcpAuditProcTree) killTree(cmd *exec.Cmd) {
	if p == nil {
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return
	}
	p.mu.Lock()
	if p.killed {
		p.mu.Unlock()
		return
	}
	p.killed = true
	pgid := p.pgid
	p.mu.Unlock()

	if pgid <= 0 && cmd != nil && cmd.Process != nil {
		pgid = cmd.Process.Pid
	}
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (p *mcpAuditProcTree) close() {}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
