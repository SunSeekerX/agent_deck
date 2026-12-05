//go:build windows

package softwaremgr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type commandOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *commandOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if remaining := b.limit - b.buf.Len(); remaining > 0 {
		_, _ = b.buf.Write(p[:min(n, remaining)])
		if n > remaining {
			b.truncated = true
		}
	} else if n > 0 {
		b.truncated = true
	}
	return n, nil
}

func (b *commandOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func jobActiveProcesses(job windows.Handle) (uint32, error) {
	var info struct {
		UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
		PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return info.ActiveProcesses, err
}

func waitCommandJob(ctx context.Context, job windows.Handle) error {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		n, err := jobActiveProcesses(job)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// runCommandInJob waits for the complete uninstall tree; only its standard
// handles are inherited, and output is drained even after its capture limit.
func runCommandInJob(ctx context.Context, exe, cmdLine string, hideWindow bool) (int, string, bool, error) {
	return runCommandWithCapture(ctx, exe, cmdLine, hideWindow, 64<<10, false)
}

func runScanCommand(ctx context.Context, exe string, args ...string) (string, error) {
	code, output, _, err := runCommandWithCapture(ctx, exe, windows.ComposeCommandLine(append([]string{exe}, args...)), true, 8<<20, true)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("%s exited with code %d: %s", exe, code, truncateStr(output, 240))
	}
	return output, nil
}

func runCommandWithCapture(ctx context.Context, exe, cmdLine string, hideWindow bool, captureLimit int, rejectTruncated bool) (int, string, bool, error) {
	if err := ctx.Err(); err != nil {
		return 1, "", errors.Is(err, context.Canceled), err
	}
	resolved, err := exec.LookPath(exe)
	if err != nil {
		return 1, "", false, err
	}
	appPtr, err := windows.UTF16PtrFromString(resolved)
	if err != nil {
		return 1, "", false, err
	}
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 1, "", false, err
	}
	job, err := createKillOnCloseJob()
	if err != nil {
		return 1, "", false, err
	}
	defer windows.CloseHandle(job)

	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		return 1, "", false, err
	}
	defer rPipe.Close()
	defer wPipe.Close()
	nul, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		return 1, "", false, err
	}
	defer nul.Close()
	var childOut, childIn windows.Handle
	cur := windows.CurrentProcess()
	if err := windows.DuplicateHandle(cur, windows.Handle(wPipe.Fd()), cur, &childOut, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return 1, "", false, err
	}
	defer func() {
		if childOut != 0 {
			windows.CloseHandle(childOut)
		}
	}()
	if err := windows.DuplicateHandle(cur, windows.Handle(nul.Fd()), cur, &childIn, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return 1, "", false, err
	}
	defer windows.CloseHandle(childIn)
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 1, "", false, err
	}
	defer attrs.Delete()
	inherited := []windows.Handle{childIn, childOut}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
		return 1, "", false, err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = childIn, childOut, childOut
	si.ProcThreadAttributeList = attrs.List()
	flags := uint32(windows.CREATE_SUSPENDED | windows.EXTENDED_STARTUPINFO_PRESENT)
	if hideWindow {
		flags |= windows.CREATE_NO_WINDOW
		si.Flags |= windows.STARTF_USESHOWWINDOW
		si.ShowWindow = windows.SW_HIDE
	}
	var pi windows.ProcessInformation
	err = windows.CreateProcess(appPtr, cmdPtr, nil, nil, true, flags, nil, nil, &si.StartupInfo, &pi)
	runtime.KeepAlive(inherited)
	runtime.KeepAlive(attrs)
	if err != nil {
		return 1, "", false, err
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 3000)
		return 1, "", false, fmt.Errorf("assign uninstall process to job: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return 1, "", errors.Is(err, context.Canceled), err
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return 1, "", false, err
	}
	// Drop every parent copy of the output writer before waiting for EOF.
	windows.CloseHandle(childOut)
	childOut = 0
	wPipe.Close()

	output := commandOutput{limit: captureLimit}
	outDone := make(chan struct{})
	go func() { defer close(outDone); _, _ = io.Copy(&output, rPipe) }()
	runErr := waitCommandJob(ctx, job)
	if runErr != nil {
		killErr := windows.TerminateJobObject(job, 1)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cleanupErr := waitCommandJob(cleanupCtx, job)
		cancel()
		runErr = errors.Join(runErr, killErr, cleanupErr)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
		runErr = errors.Join(runErr, err)
	}
	select {
	case <-outDone:
	case <-time.After(time.Second):
		_ = rPipe.Close()
		select {
		case <-outDone:
		case <-time.After(time.Second):
			runErr = errors.Join(runErr, errors.New("uninstaller output did not close"))
		}
	}
	output.mu.Lock()
	truncated := output.truncated
	output.mu.Unlock()
	if rejectTruncated && truncated {
		runErr = errors.Join(runErr, errors.New("command output exceeded capture limit"))
	}
	return int(code), output.String(), errors.Is(ctx.Err(), context.Canceled), runErr
}
