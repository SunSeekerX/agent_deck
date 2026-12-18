//go:build windows

package registry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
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
)

func runHiddenCmdInJob(parent context.Context, timeout time.Duration, input, name string, args ...string) (string, error) {
	var stdin *string
	if input != "" {
		stdin = &input
	}
	return runVersionCommandWin(parent, timeout, stdin, name, args...)
}

type versionOutputBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *versionOutputBuffer) String() string { return b.buffer.String() }

func (b *versionOutputBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := b.limit - b.buffer.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.buffer.Write(p)
	}
	return n, nil
}

func runVersionCommandWin(parent context.Context, timeout time.Duration, stdin *string, name string, args ...string) (string, error) {
	return runJobCommand(parent, timeout, stdin, nil, name, args...)
}

// runJobCommand binds a suspended child to the job before any user code runs.
// Duplex clients need a separate stderr and an isolated working directory.
func runJobCommand(parent context.Context, timeout time.Duration, stdin *string, dialog *cliDialog, name string, args ...string) (string, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	var appName, cmdLine string
	var err error
	if dialog != nil {
		appName, cmdLine, err = delegateCommandLine(name, args)
	} else {
		appName, cmdLine, err = resolveVersionCommandLine(name, args)
	}
	if err != nil {
		return "", err
	}
	appNameUTF16, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		return "", err
	}
	cmdLineUTF16, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return "", err
	}

	var dir *uint16
	var envBlock []uint16
	var errHandle windows.Handle
	if dialog != nil {
		envBlock, err = buildUTF16EnvBlock(dialog.env)
		if err != nil {
			return "", err
		}
		dir, err = windows.UTF16PtrFromString(dialog.dir)
		if err != nil {
			return "", err
		}
		nul, _ := windows.UTF16PtrFromString("NUL")
		sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
		errHandle, err = windows.CreateFile(nul, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &sa, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			return "", err
		}
		defer windows.CloseHandle(errHandle)
	}

	// 1. 先创建 KILL_ON_JOB_CLOSE Job Object，供挂起进程在 ResumeThread 前原子绑定
	job, err := createVersionJob()
	if err != nil {
		return "", err
	}
	jobClosed := false
	closeJob := func() {
		if job != 0 && !jobClosed {
			jobClosed = true
			_ = windows.CloseHandle(job)
		}
	}
	defer closeJob()

	// 2. 创建隔离标准输入/合并输出管道，并通过 PROC_THREAD_ATTRIBUTE_HANDLE_LIST 仅向子进程暴露这 2 个句柄
	var (
		inR, inW   windows.Handle
		outR, outW windows.Handle
	)
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		return "", err
	}
	if err := windows.SetHandleInformation(outW, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return "", err
	}

	if stdin != nil || dialog != nil {
		if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return "", err
		}
		if err := windows.SetHandleInformation(inR, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			_ = windows.CloseHandle(inR)
			_ = windows.CloseHandle(inW)
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return "", err
		}
	} else {
		nulPath, _ := windows.UTF16PtrFromString("NUL")
		saInherit := windows.SecurityAttributes{
			Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			InheritHandle: 1,
		}
		inR, err = windows.CreateFile(
			nulPath,
			windows.GENERIC_READ,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			&saInherit,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return "", err
		}
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(inR)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return "", err
	}
	defer attrList.Delete()

	inheritHandles := []windows.Handle{inR, outW}
	if dialog != nil {
		inheritHandles = append(inheritHandles, errHandle)
	}
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&inheritHandles[0]),
		uintptr(len(inheritHandles))*unsafe.Sizeof(inheritHandles[0]),
	); err != nil {
		_ = windows.CloseHandle(inR)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return "", err
	}

	var siEx windows.StartupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	siEx.StartupInfo.StdInput = inR
	siEx.StartupInfo.StdOutput = outW
	siEx.StartupInfo.StdErr = outW
	if dialog != nil {
		siEx.StartupInfo.StdErr = errHandle
	}
	siEx.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	createFlags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.EXTENDED_STARTUPINFO_PRESENT)
	var envPtr *uint16
	if len(envBlock) > 0 {
		createFlags |= windows.CREATE_UNICODE_ENVIRONMENT
		envPtr = &envBlock[0]
	}
	createErr := windows.CreateProcess(
		appNameUTF16,
		cmdLineUTF16,
		nil,
		nil,
		true,
		createFlags,
		envPtr,
		dir,
		&siEx.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(inheritHandles)
	runtime.KeepAlive(attrList)

	// 子进程已继承其端点，父进程立即关闭子端句柄
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if createErr != nil {
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return "", createErr
	}
	defer windows.CloseHandle(pi.Process)

	// 3. 在挂起状态下（首条指令执行前）绑定 Job Object，确保所有派生子孙进程 100% 归属该 Job
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return "", fmt.Errorf("assign version command to job: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return "", err
	}

	if _, rerr := windows.ResumeThread(pi.Thread); rerr != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return "", rerr
	}
	_ = windows.CloseHandle(pi.Thread)

	if dialog != nil {
		return communicateCLI(ctx, job, pi.Process, inW, outR, dialog)
	}
	// 4. 后台投递 stdin 与流式读取合并输出
	inputDone := make(chan struct{})
	var inputFile *os.File
	if inW != 0 {
		inFile := os.NewFile(uintptr(inW), "cmd_stdin")
		inputFile = inFile
		inputData := *stdin
		go func() {
			defer close(inputDone)
			_, _ = io.WriteString(inFile, inputData)
			_ = inFile.Close()
		}()
	} else {
		close(inputDone)
	}

	outFile := os.NewFile(uintptr(outR), "cmd_stdout")
	var closeOutOnce sync.Once
	closeOutFile := func(cancelIO bool) {
		closeOutOnce.Do(func() {
			if cancelIO {
				_ = windows.CancelIoEx(windows.Handle(outFile.Fd()), nil)
			}
			_ = outFile.Close()
		})
	}
	outBuf := versionOutputBuffer{limit: 256 << 10}
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(&outBuf, outFile)
		closeOutFile(false)
	}()

	waitCh := make(chan error, 1)
	go func() {
		_, werr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		if werr != nil {
			waitCh <- werr
			return
		}
		var code uint32
		if gerr := windows.GetExitCodeProcess(pi.Process, &code); gerr != nil {
			waitCh <- gerr
			return
		}
		if code != 0 {
			waitCh <- fmt.Errorf("exit status %d", code)
			return
		}
		waitCh <- nil
	}()

	var runErr error
	select {
	case runErr = <-waitCh:
		// 进程已退出：优先短等管道自然 EOF，随后关闭 Job 回收可能残留并占用管道的孤儿孙进程
		select {
		case <-outDone:
		case <-time.After(150 * time.Millisecond):
			_ = windows.TerminateJobObject(job, 0)
			select {
			case <-outDone:
			case <-time.After(1000 * time.Millisecond):
				closeOutFile(true)
				<-outDone
			}
		}
	case <-ctx.Done():
		_ = windows.TerminateJobObject(job, 1)
		select {
		case <-waitCh:
		case <-time.After(1500 * time.Millisecond):
		}
		select {
		case <-outDone:
		case <-time.After(800 * time.Millisecond):
			closeOutFile(true)
			<-outDone
		}
		runErr = ctx.Err()
	}
	_ = windows.TerminateJobObject(job, 0)
	if err := waitVersionJobEmpty(job, time.Second); err != nil && runErr == nil {
		runErr = err
	}
	select {
	case <-inputDone:
	case <-time.After(time.Second):
		if inputFile != nil {
			_ = windows.CancelIoEx(windows.Handle(inputFile.Fd()), nil)
			_ = inputFile.Close()
		}
		<-inputDone
	}
	return strings.TrimSpace(outBuf.String()), runErr
}

func resolveVersionCommandLine(name string, args []string) (appName, cmdLine string, err error) {
	exePath, lerr := exec.LookPath(name)
	if lerr != nil && !errors.Is(lerr, exec.ErrDot) {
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
			comSpec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		}
		if resolved, cerr := exec.LookPath(comSpec); cerr == nil {
			comSpec = resolved
		}
		return comSpec, fmt.Sprintf(`"%s" /d /c "%s"`, comSpec, buildVersionBatchCommand(exePath, args)), nil
	}
	all := make([]string, 0, len(args)+1)
	all = append(all, exePath)
	all = append(all, args...)
	return exePath, windows.ComposeCommandLine(all), nil
}

func buildVersionBatchCommand(exePath string, args []string) string {
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(strings.ReplaceAll(exePath, `"`, `""`))
	b.WriteByte('"')
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}

func createVersionJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || job == 0 {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func waitVersionJobEmpty(job windows.Handle, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var info struct {
			UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
			PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
		}
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
		if err != nil {
			return err
		}
		if info.ActiveProcesses == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("version command job still has %d processes", info.ActiveProcesses)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
