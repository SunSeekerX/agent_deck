//go:build windows

package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

// Use the same PATH, native install directories, shim and desktop checks as
// AgentDeck discovery. Only executable Windows entry points can be delegated.
func delegatePath(bin string) string {
	home, _ := os.UserHomeDir()
	path := probeHostWindowsCLI(AgentSpec{CLICommand: bin}, envscan.Environment{Kind: envscan.KindWindows, HomeDir: home})
	if strings.EqualFold(filepath.Ext(path), ".ps1") {
		// Some Windows profiles prefer PowerShell shims in PATHEXT.
		cmd := strings.TrimSuffix(path, filepath.Ext(path)) + ".cmd"
		if isRegularFile(cmd) {
			path = cmd
		}
	}
	if !validDelegatePath(path, bin) {
		return ""
	}
	return path
}

func validDelegatePath(path, bin string) bool {
	if bin == "" || !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || strings.ContainsAny(path, "\r\n%!\"") {
		return false
	}
	ext := filepath.Ext(path)
	switch strings.ToLower(ext) {
	case ".exe":
		if gui, known := isWindowsGUIExecutable(path); known && gui {
			return false
		}
	case ".cmd", ".bat":
	default:
		return false
	}
	return strings.EqualFold(filepath.Base(path), bin+ext) &&
		!strings.Contains(strings.ToLower(filepath.ToSlash(filepath.Clean(path))), "/node_modules/.bin/")
}

func delegateCommandLine(path string, args []string) (string, string, error) {
	// Do not search PATHEXT again or switch to another shim if the one
	// authorized for this task has disappeared since discovery.
	if !isRegularFile(path) {
		return "", "", errCLIResult
	}
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		return path, windows.ComposeCommandLine(append([]string{path}, args...)), nil
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", "", err
	}
	cmd := filepath.Join(system, "cmd.exe")
	return cmd, fmt.Sprintf("\"%s\" /d /q /s /v:off /c \"%s\"", cmd, buildVersionBatchCommand(path, args)), nil
}

func runDelegation(ctx context.Context, dialog *cliDialog, path string, args []string) (string, error) {
	return runJobCommand(ctx, 8*time.Minute, nil, dialog, path, args...)
}

func communicateCLI(ctx context.Context, job, proc, in, out windows.Handle, dialog *cliDialog) (string, error) {
	input := os.NewFile(uintptr(in), "request")
	output := os.NewFile(uintptr(out), "response")
	defer input.Close()
	defer output.Close()
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := dialog.exchange(input, output)
		// On early failure the writer may still be blocked in WriteFile.
		// Terminate the job before Close waits for its pending write.
		if dialog.acp && err == nil {
			_ = input.Close()
		}
		done <- result{text, err}
	}()
	killed := make(chan struct{})
	kill := func() {
		_ = windows.TerminateJobObject(job, 1)
		close(killed)
	}
	stop := context.AfterFunc(ctx, kill)
	defer func() {
		if !stop() {
			<-killed
		}
	}()
	exited := make(chan error, 1)
	go func() {
		_, err := windows.WaitForSingleObject(proc, windows.INFINITE)
		var code uint32
		if err == nil {
			err = windows.GetExitCodeProcess(proc, &code)
		}
		if err == nil && code != 0 {
			err = errors.New("CLI failed")
		}
		exited <- err
	}()
	var r result
	var exitErr error
	select {
	case exitErr = <-exited:
		// A descendant may retain an inherited writer even after its parent exited.
		_ = windows.TerminateJobObject(job, 0)
		r = <-done
	case r = <-done:
		if r.err != nil {
			_ = windows.TerminateJobObject(job, 0)
		}
		if dialog.acp && r.err == nil {
			select {
			case exitErr = <-exited:
			case <-time.After(time.Second):
				_ = windows.TerminateJobObject(job, 0)
				exitErr = <-exited
			}
		} else {
			exitErr = <-exited
		}
	}
	_ = windows.TerminateJobObject(job, 0)
	if err := waitVersionJobEmpty(job, 2*time.Second); err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if r.err != nil {
		return "", r.err
	}
	if exitErr != nil {
		return "", exitErr
	}
	return r.text, nil
}
