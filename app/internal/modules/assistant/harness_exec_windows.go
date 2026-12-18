//go:build windows

package assistant

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func encodePowerShellCommand(script string) string {
	u16 := utf16.Encode([]rune(script))
	raw := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(raw[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func createWindowsKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create windows job object: %w", err)
	}
	if job == 0 {
		return 0, errors.New("create windows job object: zero handle")
	}
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limit)),
		uint32(unsafe.Sizeof(limit)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("configure windows job object: %w", err)
	}
	return job, nil
}

func waitWindowsJobEmpty(job windows.Handle, timeout time.Duration) {
	if job == 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for {
		var info struct {
			UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
			PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
		}
		err := windows.QueryInformationJobObject(
			job,
			windows.JobObjectBasicAccountingInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
			nil,
		)
		if err != nil || info.ActiveProcesses == 0 || time.Now().After(deadline) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// buildWindowsEnvBlock builds a sorted, case-insensitively deduplicated UTF-16
// double-NUL-terminated environment block for CreateProcessW.
func buildWindowsEnvBlock(env []string) ([]uint16, error) {
	type kvEntry struct {
		upper string
		raw   string
	}
	indexByUpper := make(map[string]int, len(env))
	entries := make([]kvEntry, 0, len(env))
	for _, kv := range env {
		if kv == "" || strings.IndexByte(kv, 0) >= 0 {
			continue
		}
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		up := strings.ToUpper(kv[:eq])
		if idx, exists := indexByUpper[up]; exists {
			entries[idx].raw = kv
		} else {
			indexByUpper[up] = len(entries)
			entries = append(entries, kvEntry{upper: up, raw: kv})
		}
	}
	slices.SortFunc(entries, func(a, b kvEntry) int {
		return strings.Compare(a.upper, b.upper)
	})

	if len(entries) == 0 {
		return []uint16{0, 0}, nil
	}
	block := make([]uint16, 0, len(entries)*32+2)
	for _, e := range entries {
		u16, err := windows.UTF16FromString(e.raw)
		if err != nil {
			return nil, fmt.Errorf("encode windows env %q: %w", e.upper, err)
		}
		block = append(block, u16...)
	}
	block = append(block, 0)
	return block, nil
}

func resolvePlatformShellCommand(req ExecRequest) (appName, cmdLine string, err error) {
	if req.Shell == "powershell" {
		ps, lerr := exec.LookPath("powershell.exe")
		if lerr != nil {
			sysRoot := os.Getenv("SystemRoot")
			if sysRoot != "" {
				ps = filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			} else {
				ps = "powershell.exe"
			}
		}
		if abs, aerr := filepath.Abs(ps); aerr == nil {
			ps = abs
		}
		encoded := encodePowerShellCommand(req.Command)
		cmdLine = windows.ComposeCommandLine([]string{
			ps,
			"-NoProfile",
			"-NonInteractive",
			"-ExecutionPolicy",
			"Bypass",
			"-EncodedCommand",
			encoded,
		})
		return ps, cmdLine, nil
	}

	comspec := strings.TrimSpace(os.Getenv("COMSPEC"))
	if comspec == "" {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot != "" {
			comspec = filepath.Join(sysRoot, "System32", "cmd.exe")
		} else {
			comspec = "cmd.exe"
		}
	}
	if resolved, lerr := exec.LookPath(comspec); lerr == nil {
		comspec = resolved
	}
	if abs, aerr := filepath.Abs(comspec); aerr == nil {
		comspec = abs
	}
	cmdLine = `"` + comspec + `" /d /s /c "` + req.Command + `"`
	return comspec, cmdLine, nil
}

func runPlatformCommand(ctx context.Context, req ExecRequest) (ExecResult, error) {
	execCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	if err := execCtx.Err(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ExecResult{ExitCode: -1}, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return ExecResult{ExitCode: -1, TimedOut: true}, &ExecError{ExitCode: -1, TimedOut: true, Err: context.DeadlineExceeded}
		}
		return ExecResult{ExitCode: -1}, err
	}

	started := time.Now()

	appName, cmdLine, err := resolvePlatformShellCommand(req)
	if err != nil {
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
	}
	appNameUTF16, err := windows.UTF16FromString(appName)
	if err != nil {
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
	}
	cmdLineUTF16, err := windows.UTF16FromString(cmdLine)
	if err != nil {
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
	}

	var dirUTF16 []uint16
	var dirPtr *uint16
	if req.WorkDir != "" {
		dirUTF16, err = windows.UTF16FromString(req.WorkDir)
		if err != nil {
			return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
		}
		dirPtr = &dirUTF16[0]
	}

	var envBlock []uint16
	var envPtr *uint16
	if len(req.Env) > 0 {
		envBlock, err = buildWindowsEnvBlock(append(os.Environ(), req.Env...))
		if err != nil {
			return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
		}
		envPtr = &envBlock[0]
	}

	// 1. Create Windows Job Object FIRST with KILL_ON_JOB_CLOSE; never ignore failures.
	job, err := createWindowsKillOnCloseJob()
	if err != nil {
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
	}
	var jobMu sync.Mutex
	terminateJob := func(code uint32) {
		jobMu.Lock()
		if job != 0 {
			_ = windows.TerminateJobObject(job, code)
		}
		jobMu.Unlock()
	}
	waitJobEmpty := func(d time.Duration) {
		jobMu.Lock()
		h := job
		jobMu.Unlock()
		if h != 0 {
			waitWindowsJobEmpty(h, d)
		}
	}
	closeJob := func() {
		jobMu.Lock()
		if job != 0 {
			_ = windows.CloseHandle(job)
			job = 0
		}
		jobMu.Unlock()
	}
	defer closeJob()

	// 2. Create non-inheritable stdout/stderr pipes initially; enable inheritance ONLY on child
	//    ends inside ForkLock with an explicit PROC_THREAD_ATTRIBUTE_HANDLE_LIST.
	var outR, outW, errR, errW windows.Handle
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, fmt.Errorf("create stdout pipe: %w", err)
	}
	if err := windows.CreatePipe(&errR, &errW, nil, 0); err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, fmt.Errorf("create stderr pipe: %w", err)
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		_ = windows.CloseHandle(errR)
		_ = windows.CloseHandle(errW)
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, fmt.Errorf("alloc proc thread attribute list: %w", err)
	}
	defer attrList.Delete()

	nulPath, err := windows.UTF16PtrFromString("NUL")
	if err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		_ = windows.CloseHandle(errR)
		_ = windows.CloseHandle(errW)
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
	}

	// 3. Spawn child process SUSPENDED with STARTF_USESTDHANDLES and explicit handle list.
	var pi windows.ProcessInformation
	var createErr error
	syscall.ForkLock.Lock()
	var inR windows.Handle
	saInherit := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	inR, createErr = windows.CreateFile(
		nulPath,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&saInherit,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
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

		createFlags := uint32(windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED | windows.EXTENDED_STARTUPINFO_PRESENT)
		if envPtr != nil {
			createFlags |= windows.CREATE_UNICODE_ENVIRONMENT
		}
		createErr = windows.CreateProcess(
			&appNameUTF16[0],
			&cmdLineUTF16[0],
			nil,
			nil,
			true,
			createFlags,
			envPtr,
			dirPtr,
			&siEx.StartupInfo,
			&pi,
		)
		runtime.KeepAlive(appNameUTF16)
		runtime.KeepAlive(cmdLineUTF16)
		runtime.KeepAlive(dirUTF16)
		runtime.KeepAlive(envBlock)
		runtime.KeepAlive(inheritHandles)
		runtime.KeepAlive(attrList)
	}
	// Close parent copies of child-side handles immediately before releasing ForkLock
	// so pipe readers always hit EOF when child/job exits and no concurrent spawn inherits them.
	if inR != 0 {
		_ = windows.CloseHandle(inR)
	}
	_ = windows.CloseHandle(outW)
	_ = windows.CloseHandle(errW)
	syscall.ForkLock.Unlock()

	if createErr != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(errR)
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, createErr
	}

	cleanupSuspendedFailure := func() {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(errR)
	}

	// 4. Bind the suspended process to the Job Object BEFORE a single user instruction executes.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		cleanupSuspendedFailure()
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, fmt.Errorf("assign process to windows job object: %w", err)
	}

	if err := execCtx.Err(); err != nil {
		terminateJob(1)
		cleanupSuspendedFailure()
		waitJobEmpty(time.Second)
		if errors.Is(ctx.Err(), context.Canceled) {
			return ExecResult{ExitCode: -1, DurationMs: time.Since(started).Milliseconds()}, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return ExecResult{ExitCode: -1, TimedOut: true, DurationMs: time.Since(started).Milliseconds()}, &ExecError{
				ExitCode: -1,
				TimedOut: true,
				Err:      context.DeadlineExceeded,
			}
		}
		return ExecResult{ExitCode: -1, DurationMs: time.Since(started).Milliseconds()}, err
	}

	// 5. Resume the primary thread ONLY after successful Job assignment, then close thread handle.
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		terminateJob(1)
		cleanupSuspendedFailure()
		waitJobEmpty(time.Second)
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, fmt.Errorf("resume process thread: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)

	// 6. Drain stdout and stderr concurrently into cappedBuffer while waiting on pi.Process.
	stdoutBuf := &cappedBuffer{limit: req.MaxOut}
	stderrLimit := req.MaxOut / 2
	if stderrLimit < 4096 {
		stderrLimit = req.MaxOut
	}
	stderrBuf := &cappedBuffer{limit: stderrLimit}

	outFile := os.NewFile(uintptr(outR), "exec_stdout")
	errFile := os.NewFile(uintptr(errR), "exec_stderr")
	var closeOutOnce, closeErrOnce sync.Once
	closePipeFile := func(f *os.File, once *sync.Once, cancelIO bool) {
		once.Do(func() {
			if cancelIO {
				cancelStdioFileIO(f)
			}
			_ = f.Close()
		})
	}

	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(stdoutBuf, outFile)
		closePipeFile(outFile, &closeOutOnce, false)
	}()

	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		_, _ = io.Copy(stderrBuf, errFile)
		closePipeFile(errFile, &closeErrOnce, false)
	}()

	stopKill := context.AfterFunc(execCtx, func() {
		terminateJob(1)
	})

	_, waitErr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
	var exitCode uint32
	if waitErr == nil {
		waitErr = windows.GetExitCodeProcess(pi.Process, &exitCode)
	}
	stopKill()

	drainBoth := func(timeout time.Duration) bool {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		outCh, errCh := outDone, errDone
		for outCh != nil || errCh != nil {
			select {
			case <-outCh:
				outCh = nil
			case <-errCh:
				errCh = nil
			case <-timer.C:
				return false
			}
		}
		return true
	}

	// On normal exit, give already-buffered output a short natural EOF window before
	// terminating any lingering grandchildren in the job; on timeout/cancel terminate immediately.
	if execCtx.Err() == nil {
		if !drainBoth(100 * time.Millisecond) {
			terminateJob(0)
		}
	} else {
		terminateJob(1)
	}
	terminateJob(0)
	waitJobEmpty(time.Second)

	if !drainBoth(2 * time.Second) {
		closePipeFile(outFile, &closeOutOnce, true)
		closePipeFile(errFile, &closeErrOnce, true)
		<-outDone
		<-errDone
	}
	closePipeFile(outFile, &closeOutOnce, false)
	closePipeFile(errFile, &closeErrOnce, false)
	_ = windows.CloseHandle(pi.Process)

	res := ExecResult{
		Stdout:     stdoutBuf.String(),
		Stderr:     stderrBuf.String(),
		Truncated:  stdoutBuf.Truncated() || stderrBuf.Truncated(),
		DurationMs: time.Since(started).Milliseconds(),
	}

	if errors.Is(ctx.Err(), context.Canceled) {
		res.ExitCode = -1
		return res, ctx.Err()
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, &ExecError{
			ExitCode: -1,
			TimedOut: true,
			Err:      context.DeadlineExceeded,
		}
	}
	if ctx.Err() != nil {
		res.ExitCode = -1
		return res, ctx.Err()
	}
	if waitErr != nil {
		res.ExitCode = -1
		return res, waitErr
	}
	if exitCode != 0 {
		res.ExitCode = int(exitCode)
		return res, &ExecError{
			ExitCode: res.ExitCode,
		}
	}
	res.ExitCode = 0
	return res, nil
}
