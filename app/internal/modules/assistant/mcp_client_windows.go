//go:build windows

package assistant

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func cancelStdioFileIO(v any) {
	if v == nil {
		return
	}
	if rc, ok := v.(interface{ SyscallConn() (syscall.RawConn, error) }); ok {
		if sc, err := rc.SyscallConn(); err == nil {
			_ = sc.Control(func(fd uintptr) {
				_ = windows.CancelIoEx(windows.Handle(fd), nil)
			})
		}
	}
}

type mcpStdioProcess struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	pidVal int

	errFile      *os.File
	closeErrOnce sync.Once
	errDone      chan struct{}

	mu         sync.Mutex
	job        windows.Handle
	proc       windows.Handle
	terminated bool
}

func resolveMCPWindowsCommand(cmdName string, args []string) (appName, cmdLine string, err error) {
	exePath, lerr := exec.LookPath(cmdName)
	if lerr != nil {
		return "", "", lerr
	}
	if !filepath.IsAbs(exePath) {
		if abs, aerr := filepath.Abs(exePath); aerr == nil {
			exePath = abs
		}
	}
	ext := strings.ToLower(filepath.Ext(exePath))
	if ext == ".cmd" || ext == ".bat" {
		comSpec := strings.TrimSpace(os.Getenv("ComSpec"))
		if comSpec == "" {
			sysRoot := os.Getenv("SystemRoot")
			if sysRoot != "" {
				comSpec = filepath.Join(sysRoot, "System32", "cmd.exe")
			} else {
				comSpec = "cmd.exe"
			}
		}
		if resolved, cerr := exec.LookPath(comSpec); cerr == nil {
			comSpec = resolved
		}
		if abs, aerr := filepath.Abs(comSpec); aerr == nil {
			comSpec = abs
		}
		var b strings.Builder
		b.WriteByte('"')
		b.WriteString(strings.ReplaceAll(exePath, `"`, `""`))
		b.WriteByte('"')
		for _, a := range args {
			b.WriteByte(' ')
			b.WriteString(syscall.EscapeArg(a))
		}
		return comSpec, fmt.Sprintf(`"%s" /d /c "%s"`, comSpec, b.String()), nil
	}

	all := make([]string, 0, len(args)+1)
	all = append(all, exePath)
	all = append(all, args...)
	return exePath, windows.ComposeCommandLine(all), nil
}

// startMCPStdioProcess spawns an MCP stdio child process suspended inside a
// KILL_ON_JOB_CLOSE Windows Job Object before resuming its primary thread,
// eliminating the child-tree escape window and never ignoring Job Object errors.
func startMCPStdioProcess(cmdName string, args []string, env []string, stderrWriter io.Writer) (*mcpStdioProcess, error) {
	appName, cmdLine, err := resolveMCPWindowsCommand(cmdName, args)
	if err != nil {
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, err)
	}
	appNameUTF16, err := windows.UTF16FromString(appName)
	if err != nil {
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, err)
	}
	cmdLineUTF16, err := windows.UTF16FromString(cmdLine)
	if err != nil {
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, err)
	}
	envBlock, err := buildWindowsEnvBlock(env)
	if err != nil {
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, err)
	}

	// 1. Create Windows Job Object FIRST; fail immediately if creation/configuration fails.
	job, err := createWindowsKillOnCloseJob()
	if err != nil {
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, err)
	}

	// 2. Create stdin/stdout/stderr pipes (non-inheritable initially).
	var inR, inW, outR, outW, errR, errW windows.Handle
	closeAllPipes := func() {
		for _, h := range []windows.Handle{inR, inW, outR, outW, errR, errW} {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
		}
	}
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("mcp stdio stdin pipe: %w", err)
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		closeAllPipes()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("mcp stdio stdout pipe: %w", err)
	}
	if err := windows.CreatePipe(&errR, &errW, nil, 0); err != nil {
		closeAllPipes()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("mcp stdio stderr pipe: %w", err)
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		closeAllPipes()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("mcp stdio attr list: %w", err)
	}
	defer attrList.Delete()

	// 3. Launch child SUSPENDED with explicit handle inheritance list under ForkLock.
	var pi windows.ProcessInformation
	var createErr error
	syscall.ForkLock.Lock()
	createErr = windows.SetHandleInformation(inR, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	if createErr == nil {
		createErr = windows.SetHandleInformation(outW, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	}
	if createErr == nil {
		createErr = windows.SetHandleInformation(errW, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	}
	var inheritHandles []windows.Handle
	if createErr == nil {
		inheritHandles = []windows.Handle{inR, outW, errW}
		createErr = attrList.Update(
			windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
			unsafe.Pointer(&inheritHandles[0]),
			uintptr(len(inheritHandles))*unsafe.Sizeof(inheritHandles[0]),
		)
	}
	if createErr == nil {
		var siEx windows.StartupInfoEx
		siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
		siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
		siEx.StartupInfo.StdInput = inR
		siEx.StartupInfo.StdOutput = outW
		siEx.StartupInfo.StdErr = errW
		siEx.ProcThreadAttributeList = attrList.List()

		createFlags := uint32(
			windows.CREATE_NO_WINDOW |
				windows.CREATE_SUSPENDED |
				windows.EXTENDED_STARTUPINFO_PRESENT |
				windows.CREATE_UNICODE_ENVIRONMENT,
		)
		createErr = windows.CreateProcess(
			&appNameUTF16[0],
			&cmdLineUTF16[0],
			nil,
			nil,
			true,
			createFlags,
			&envBlock[0],
			nil,
			&siEx.StartupInfo,
			&pi,
		)
		runtime.KeepAlive(appNameUTF16)
		runtime.KeepAlive(cmdLineUTF16)
		runtime.KeepAlive(envBlock)
		runtime.KeepAlive(inheritHandles)
		runtime.KeepAlive(attrList)
	}
	// Close parent copies of child-side pipe ends immediately before releasing ForkLock.
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	_ = windows.CloseHandle(errW)
	syscall.ForkLock.Unlock()

	if createErr != nil {
		_ = windows.CloseHandle(inW)
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(errR)
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("start mcp stdio %q: %w", cmdName, createErr)
	}

	abortStart := func() {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		_ = windows.CloseHandle(inW)
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(errR)
		_ = windows.CloseHandle(job)
	}

	// 4. Assign suspended process to Job Object BEFORE resuming primary thread.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		abortStart()
		return nil, fmt.Errorf("assign mcp stdio %q to windows job object: %w", cmdName, err)
	}

	// 5. Resume primary thread ONLY after Job assignment succeeded, then close thread handle.
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		abortStart()
		return nil, fmt.Errorf("resume mcp stdio %q: %w", cmdName, err)
	}
	_ = windows.CloseHandle(pi.Thread)

	inFile := os.NewFile(uintptr(inW), "mcp_stdin")
	outFile := os.NewFile(uintptr(outR), "mcp_stdout")
	errFile := os.NewFile(uintptr(errR), "mcp_stderr")

	p := &mcpStdioProcess{
		stdin:   inFile,
		stdout:  outFile,
		pidVal:  int(pi.ProcessId),
		errFile: errFile,
		errDone: make(chan struct{}),
		job:     job,
		proc:    pi.Process,
	}

	dst := stderrWriter
	if dst == nil {
		dst = io.Discard
	}
	go func() {
		defer close(p.errDone)
		_, _ = io.Copy(dst, errFile)
		p.closeErrFile(false)
	}()

	return p, nil
}

func (p *mcpStdioProcess) closeErrFile(cancelIO bool) {
	if p == nil || p.errFile == nil {
		return
	}
	p.closeErrOnce.Do(func() {
		if cancelIO {
			cancelStdioFileIO(p.errFile)
		}
		_ = p.errFile.Close()
	})
}

func (p *mcpStdioProcess) pid() int {
	if p == nil {
		return 0
	}
	return p.pidVal
}

func (p *mcpStdioProcess) wait() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	proc := p.proc
	p.mu.Unlock()
	if proc == 0 {
		return nil
	}

	_, waitErr := windows.WaitForSingleObject(proc, windows.INFINITE)
	var exitCode uint32
	if waitErr == nil {
		waitErr = windows.GetExitCodeProcess(proc, &exitCode)
	}

	p.mu.Lock()
	if p.proc == proc {
		p.proc = 0
		_ = windows.CloseHandle(proc)
	}
	p.mu.Unlock()

	if p.errDone != nil {
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-p.errDone:
			timer.Stop()
		case <-timer.C:
			p.closeErrFile(true)
			<-p.errDone
		}
	}

	if waitErr != nil {
		return waitErr
	}
	if exitCode != 0 {
		return fmt.Errorf("exit status %d", exitCode)
	}
	return nil
}

func (p *mcpStdioProcess) terminate() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.terminated {
		p.terminated = true
		if p.job != 0 {
			_ = windows.TerminateJobObject(p.job, 1)
		}
		if p.proc != 0 {
			_ = windows.TerminateProcess(p.proc, 1)
		}
	}
	p.mu.Unlock()
}

func (p *mcpStdioProcess) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	job := p.job
	p.job = 0
	p.mu.Unlock()

	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		waitWindowsJobEmpty(job, 500*time.Millisecond)
		_ = windows.CloseHandle(job)
	}
}

func mcpProcessAlive(pid int) bool {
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
