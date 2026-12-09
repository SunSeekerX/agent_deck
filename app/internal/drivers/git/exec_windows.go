//go:build windows

package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

func resolveGitTarget(dir string) gitTarget {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return gitTarget{}
	}
	if distro, unixPath, ok := envscan.ToWSLUnixPath(trimmed); ok {
		return gitTarget{
			isWSL:   true,
			distro:  distro,
			unixDir: unixPath,
			hostDir: filepath.Clean(trimmed),
		}
	}
	// Map /mnt/<drive>/... back to native Windows drive path for fast local git.exe execution.
	if winPath, ok := wslMountToWindowsPath(trimmed); ok {
		return gitTarget{
			isWSL:   false,
			hostDir: filepath.Clean(winPath),
		}
	}
	if strings.HasPrefix(trimmed, "/") {
		return gitTarget{
			isWSL:   true,
			unixDir: trimmed,
			hostDir: trimmed,
		}
	}
	return gitTarget{
		isWSL:   false,
		hostDir: filepath.Clean(trimmed),
	}
}

func canRunWSLBatch() bool { return true }

func runWSLScript(ctx context.Context, distro, unixDir, script string, posArgs ...string) (execResult, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), DefaultCommandTimeout)
		defer cancel()
	} else if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultCommandTimeout)
		defer cancel()
	}
	if unixDir == "" || strings.ContainsAny(unixDir, "\x00\r\n") {
		return execResult{}, fmt.Errorf("invalid WSL repository path")
	}
	if distro != "" && !isSafeDistroName(distro) {
		return execResult{}, fmt.Errorf("invalid WSL distribution name: %q", distro)
	}
	for _, a := range posArgs {
		if strings.ContainsAny(a, "\x00\r\n") {
			return execResult{}, fmt.Errorf("invalid WSL argument")
		}
	}

	args := make([]string, 0, len(posArgs)+12)
	if distro != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--cd", unixDir, "--", "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "sh", "-c", script, "_")
	args = append(args, posArgs...)

	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := execResult{
		stdout: stdout.String(),
		stderr: stderr.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.exitCode = exitErr.ExitCode()
		} else {
			res.exitCode = -1
		}
		return res, err
	}
	return res, nil
}

func runGit(ctx context.Context, target gitTarget, gitArgs ...string) (execResult, error) {
	return runGitWithStdin(ctx, target, "", gitArgs...)
}

func runGitWithStdin(ctx context.Context, target gitTarget, stdinText string, gitArgs ...string) (execResult, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), DefaultCommandTimeout)
		defer cancel()
	} else if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultCommandTimeout)
		defer cancel()
	}

	var cmd *exec.Cmd
	if target.isWSL {
		if target.unixDir == "" || strings.ContainsAny(target.unixDir, "\x00\r\n") {
			return execResult{}, fmt.Errorf("invalid WSL repository path")
		}
		if target.distro != "" && !isSafeDistroName(target.distro) {
			return execResult{}, fmt.Errorf("invalid WSL distribution name: %q", target.distro)
		}
		args := make([]string, 0, len(gitArgs)+10)
		if target.distro != "" {
			args = append(args, "-d", target.distro)
		}
		args = append(args, "--cd", target.unixDir, "--", "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "git", "-c", "core.quotepath=false")
		args = append(args, gitArgs...)
		cmd = exec.CommandContext(ctx, "wsl.exe", args...)
	} else {
		if target.hostDir == "" || strings.ContainsAny(target.hostDir, "\x00\r\n") {
			return execResult{}, fmt.Errorf("invalid repository path")
		}
		args := make([]string, 0, len(gitArgs)+5)
		args = append(args, "-C", target.hostDir, "-c", "core.quotepath=false")
		args = append(args, gitArgs...)
		cmd = exec.CommandContext(ctx, "git", args...)
	}

	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	} else {
		cmd.Stdin = nil
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := execResult{
		stdout: stdout.String(),
		stderr: stderr.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.exitCode = exitErr.ExitCode()
		} else {
			res.exitCode = -1
		}
		return res, err
	}
	return res, nil
}
