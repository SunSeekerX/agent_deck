//go:build windows

package syncmgr

import (
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modNtdllAudit       = windows.NewLazySystemDLL("ntdll.dll")
	procNtResumeProcess = modNtdllAudit.NewProc("NtResumeProcess")
)

type mcpAuditProcTree struct {
	mu           sync.Mutex
	job          windows.Handle
	useSuspended bool
	killed       bool
}

// prepareMCPAuditProcess 在 Windows 下隐藏控制台窗口，并创建带 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 的 Job Object。
// 若系统支持 NtResumeProcess，则以 CREATE_SUSPENDED 启动子进程，确保在执行首条指令前完成 Job Object 绑定，杜绝孙进程逃逸。
func prepareMCPAuditProcess(cmd *exec.Cmd) *mcpAuditProcTree {
	tree := &mcpAuditProcTree{}
	if cmd == nil {
		return tree
	}

	creationFlags := uint32(windows.CREATE_NO_WINDOW)
	if job, err := createKillOnCloseJobObject(); err == nil && job != 0 {
		tree.job = job
		if procNtResumeProcess.Find() == nil {
			tree.useSuspended = true
			creationFlags |= windows.CREATE_SUSPENDED
		}
	}

	attr := cmd.SysProcAttr
	if attr == nil {
		attr = &syscall.SysProcAttr{}
	}
	attr.HideWindow = true
	attr.CreationFlags |= creationFlags
	cmd.SysProcAttr = attr
	return tree
}

func createKillOnCloseJobObject() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func (p *mcpAuditProcTree) attach(cmd *exec.Cmd) error {
	if p == nil || cmd == nil || cmd.Process == nil {
		return nil
	}
	p.mu.Lock()
	job := p.job
	suspended := p.useSuspended
	p.mu.Unlock()

	if job == 0 && !suspended {
		return nil
	}

	desiredAccess := uint32(windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE)
	if suspended {
		desiredAccess |= windows.PROCESS_SUSPEND_RESUME
	}
	procHandle, err := windows.OpenProcess(desiredAccess, false, uint32(cmd.Process.Pid))
	if err != nil {
		if suspended {
			_ = cmd.Process.Kill()
			p.close()
			return fmt.Errorf("open suspended audit process %d: %w", cmd.Process.Pid, err)
		}
		p.close()
		return nil
	}
	defer func() { _ = windows.CloseHandle(procHandle) }()

	if job != 0 {
		if assignErr := windows.AssignProcessToJobObject(job, procHandle); assignErr != nil {
			// Assign 失败时释放 Job 句柄，清理阶段自动回退到 taskkill /F /T /PID
			p.close()
		}
	}
	if suspended {
		r1, _, _ := procNtResumeProcess.Call(uintptr(procHandle))
		if r1 != 0 {
			p.killTree(cmd)
			return fmt.Errorf("resume audit process %d failed (NTSTATUS 0x%x)", cmd.Process.Pid, uint32(r1))
		}
	}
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
	job := p.job
	p.job = 0
	p.mu.Unlock()

	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	} else if cmd != nil && cmd.Process != nil && cmd.Process.Pid > 0 {
		killProcessTreeFallbackWindows(cmd.Process.Pid)
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (p *mcpAuditProcTree) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	job := p.job
	p.job = 0
	p.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

func killProcessTreeFallbackWindows(pid int) {
	if pid <= 0 {
		return
	}
	tk := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
	tk.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	_ = tk.Run()
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	const stillActive = 259 // STILL_ACTIVE
	return exitCode == stillActive
}
