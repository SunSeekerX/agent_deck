//go:build windows

package agentrpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	envscan "agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

type managedProc struct {
	stdin      *os.File
	stdout     *os.File
	stderrFile *os.File
	stderrBuf  *stderrRing

	job        windows.Handle
	procHandle windows.Handle

	stderrDone chan struct{}
	exitDone   chan struct{}
	closeOnce  sync.Once
}

func (p *managedProc) stderrTail() string {
	if p == nil || p.stderrBuf == nil {
		return ""
	}
	return p.stderrBuf.String()
}

func (p *managedProc) close() error {
	if p == nil {
		return nil
	}
	var retErr error
	p.closeOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		// Give the child a brief graceful exit window on stdin EOF.
		select {
		case <-p.exitDone:
		case <-time.After(200 * time.Millisecond):
		}

		if p.job != 0 {
			_ = windows.TerminateJobObject(p.job, 0)
			if err := waitJobEmpty(p.job, 2*time.Second); err != nil {
				retErr = err
			}
			_ = windows.CloseHandle(p.job)
			p.job = 0
		}

		if p.stdout != nil {
			_ = windows.CancelIoEx(windows.Handle(p.stdout.Fd()), nil)
			_ = p.stdout.Close()
		}
		if p.stderrFile != nil {
			_ = windows.CancelIoEx(windows.Handle(p.stderrFile.Fd()), nil)
			_ = p.stderrFile.Close()
		}

		select {
		case <-p.exitDone:
		case <-time.After(500 * time.Millisecond):
		}
		select {
		case <-p.stderrDone:
		case <-time.After(500 * time.Millisecond):
		}

		if p.procHandle != 0 {
			_ = windows.CloseHandle(p.procHandle)
			p.procHandle = 0
		}
	})
	return retErr
}

func startProcess(
	ctx context.Context,
	env envscan.Environment,
	workDir, bin string,
	args []string,
	extraEnv map[string]string,
) (*managedProc, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return nil, errors.New("agentrpc: empty binary path")
	}

	var (
		appName  string
		cmdLine  string
		dirPtr   *uint16
		envBlock []uint16
		err      error
	)

	env = effectiveEnv(env)
	if env.Kind == envscan.KindWSL {
		var unixDir string
		if strings.TrimSpace(workDir) != "" {
			unixDir, err = envscan.TranslatePathForEnv(workDir, env)
			if err != nil {
				return nil, fmt.Errorf("agentrpc: translate WSL workdir: %w", err)
			}
		}
		wslExe, werr := resolveSystemWSLExe()
		if werr != nil {
			return nil, werr
		}
		wslArgs, aerr := buildWSLProcessArgs(env, unixDir, bin, args, extraEnv)
		if aerr != nil {
			return nil, aerr
		}
		appName = wslExe
		all := make([]string, 0, len(wslArgs)+1)
		all = append(all, wslExe)
		all = append(all, wslArgs...)
		cmdLine = windows.ComposeCommandLine(all)
	} else {
		var winDir string
		if strings.TrimSpace(workDir) != "" {
			winDir, err = envscan.TranslatePathForEnv(workDir, env)
			if err != nil {
				return nil, fmt.Errorf("agentrpc: translate Windows workdir: %w", err)
			}
			dirPtr, err = windows.UTF16PtrFromString(winDir)
			if err != nil {
				return nil, err
			}
		}
		appName, cmdLine, err = resolveWindowsCommandLine(bin, args)
		if err != nil {
			return nil, err
		}
		if len(extraEnv) > 0 {
			envBlock, err = buildUTF16EnvBlock(extraEnv)
			if err != nil {
				return nil, err
			}
		}
	}

	appNameUTF16, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		return nil, err
	}
	cmdLineUTF16, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return nil, err
	}

	job, err := createKillOnCloseJob()
	if err != nil {
		return nil, fmt.Errorf("agentrpc: create job object: %w", err)
	}

	var (
		inR, inW   windows.Handle
		outR, outW windows.Handle
		errR, errW windows.Handle
	)
	cleanupPreStart := func() {
		for _, h := range []windows.Handle{inR, inW, outR, outW, errR, errW, job} {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
		}
	}

	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		cleanupPreStart()
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		cleanupPreStart()
		return nil, err
	}
	if err := windows.CreatePipe(&errR, &errW, nil, 0); err != nil {
		cleanupPreStart()
		return nil, err
	}
	for _, h := range []windows.Handle{inR, outW, errW} {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			cleanupPreStart()
			return nil, err
		}
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		cleanupPreStart()
		return nil, err
	}
	defer attrList.Delete()

	inheritHandles := []windows.Handle{inR, outW, errW}
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&inheritHandles[0]),
		uintptr(len(inheritHandles))*unsafe.Sizeof(inheritHandles[0]),
	); err != nil {
		cleanupPreStart()
		return nil, err
	}

	var siEx windows.StartupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	siEx.StartupInfo.StdInput = inR
	siEx.StartupInfo.StdOutput = outW
	siEx.StartupInfo.StdErr = errW
	siEx.ProcThreadAttributeList = attrList.List()

	createFlags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.EXTENDED_STARTUPINFO_PRESENT)
	var envPtr *uint16
	if len(envBlock) > 0 {
		createFlags |= windows.CREATE_UNICODE_ENVIRONMENT
		envPtr = &envBlock[0]
	}

	var pi windows.ProcessInformation
	createErr := windows.CreateProcess(
		appNameUTF16,
		cmdLineUTF16,
		nil,
		nil,
		true,
		createFlags,
		envPtr,
		dirPtr,
		&siEx.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(inheritHandles)
	runtime.KeepAlive(attrList)

	// Parent closes child-side pipe endpoints immediately.
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	_ = windows.CloseHandle(errW)
	inR, outW, errW = 0, 0, 0

	if createErr != nil {
		cleanupPreStart()
		return nil, fmt.Errorf("agentrpc: start process %q: %w", bin, createErr)
	}

	// Bind suspended child to Job Object before ResumeThread so every descendant is owned.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupPreStart()
		return nil, fmt.Errorf("agentrpc: assign process to job: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupPreStart()
		return nil, err
	}

	if _, rerr := windows.ResumeThread(pi.Thread); rerr != nil {
		_ = windows.TerminateJobObject(job, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 1000)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupPreStart()
		return nil, fmt.Errorf("agentrpc: resume process: %w", rerr)
	}
	_ = windows.CloseHandle(pi.Thread)

	mp := &managedProc{
		stdin:      os.NewFile(uintptr(inW), "agentrpc_stdin"),
		stdout:     os.NewFile(uintptr(outR), "agentrpc_stdout"),
		stderrFile: os.NewFile(uintptr(errR), "agentrpc_stderr"),
		stderrBuf:  newStderrRing(8192),
		job:        job,
		procHandle: pi.Process,
		stderrDone: make(chan struct{}),
		exitDone:   make(chan struct{}),
	}

	go func() {
		defer close(mp.stderrDone)
		_, _ = io.Copy(mp.stderrBuf, mp.stderrFile)
	}()
	go func() {
		defer close(mp.exitDone)
		_, _ = windows.WaitForSingleObject(mp.procHandle, windows.INFINITE)
	}()

	return mp, nil
}

func resolveSystemWSLExe() (string, error) {
	if sysDir, err := windows.GetSystemDirectory(); err == nil && strings.TrimSpace(sysDir) != "" {
		cand := filepath.Join(sysDir, "wsl.exe")
		if _, serr := os.Stat(cand); serr == nil {
			return cand, nil
		}
	}
	if p, err := exec.LookPath("wsl.exe"); err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	return "", errors.New("agentrpc: system wsl.exe not found")
}

func resolveWindowsCommandLine(bin string, args []string) (appName, cmdLine string, err error) {
	exePath := bin
	if !filepath.IsAbs(exePath) {
		resolved, lerr := exec.LookPath(exePath)
		if lerr != nil && !errors.Is(lerr, exec.ErrDot) {
			return "", "", fmt.Errorf("agentrpc: locate %q: %w", bin, lerr)
		}
		exePath = resolved
	}
	if !filepath.IsAbs(exePath) {
		if abs, aerr := filepath.Abs(exePath); aerr == nil {
			exePath = abs
		}
	}
	if strings.EqualFold(filepath.Ext(exePath), ".ps1") {
		cmdSibling := strings.TrimSuffix(exePath, filepath.Ext(exePath)) + ".cmd"
		if info, serr := os.Stat(cmdSibling); serr == nil && !info.IsDir() {
			exePath = cmdSibling
		}
	}

	ext := strings.ToLower(filepath.Ext(exePath))
	if ext == ".cmd" || ext == ".bat" {
		sysDir, serr := windows.GetSystemDirectory()
		if serr != nil {
			return "", "", serr
		}
		comSpec := filepath.Join(sysDir, "cmd.exe")
		return comSpec, fmt.Sprintf(`"%s" /d /q /s /v:off /c "%s"`, comSpec, buildBatchCommand(exePath, args)), nil
	}

	all := make([]string, 0, len(args)+1)
	all = append(all, exePath)
	all = append(all, args...)
	return exePath, windows.ComposeCommandLine(all), nil
}

func buildBatchCommand(exePath string, args []string) string {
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

func buildUTF16EnvBlock(extra map[string]string) ([]uint16, error) {
	base := os.Environ()
	merged := make([]string, 0, len(base)+len(extra))
	overrideKeys := make(map[string]bool, len(extra))
	for k := range extra {
		overrideKeys[strings.ToUpper(k)] = true
	}
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && overrideKeys[strings.ToUpper(k)] {
			continue
		}
		merged = append(merged, kv)
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		merged = append(merged, k+"="+extra[k])
	}
	var block []uint16
	for _, kv := range merged {
		if strings.ContainsRune(kv, '\x00') {
			return nil, errors.New("agentrpc: NUL byte in environment variable")
		}
		block = append(block, utf16.Encode([]rune(kv))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return block, nil
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || job == 0 {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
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

func waitJobEmpty(job windows.Handle, timeout time.Duration) error {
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
		if err != nil {
			return err
		}
		if info.ActiveProcesses == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("agentrpc: job still has %d active processes", info.ActiveProcesses)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
