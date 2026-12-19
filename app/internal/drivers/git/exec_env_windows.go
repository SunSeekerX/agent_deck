//go:build windows

package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// runGitWithEnv executes git with additional environment overrides (such as GIT_INDEX_FILE)
// while preserving hidden-window execution on Windows and full WSL distro compatibility.
func runGitWithEnv(ctx context.Context, target gitTarget, extraEnv []string, gitArgs ...string) (execResult, error) {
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
		args := make([]string, 0, len(extraEnv)+len(gitArgs)+12)
		if target.distro != "" {
			args = append(args, "-d", target.distro)
		}
		args = append(args, "--cd", target.unixDir, "--", "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
		for _, kv := range extraEnv {
			if strings.ContainsAny(kv, "\x00\r\n") {
				return execResult{}, fmt.Errorf("invalid environment override")
			}
			args = append(args, kv)
		}
		args = append(args, "git", "-c", "core.quotepath=false")
		args = append(args, gitArgs...)
		cmd = exec.CommandContext(ctx, "wsl.exe", args...)
		cmd.Env = mergeEnv(os.Environ(), []string{"GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}, true)
	} else {
		if target.hostDir == "" || strings.ContainsAny(target.hostDir, "\x00\r\n") {
			return execResult{}, fmt.Errorf("invalid repository path")
		}
		args := make([]string, 0, len(gitArgs)+5)
		args = append(args, "-C", target.hostDir, "-c", "core.quotepath=false")
		args = append(args, gitArgs...)
		cmd = exec.CommandContext(ctx, "git", args...)
		overrides := make([]string, 0, len(extraEnv)+2)
		overrides = append(overrides, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		overrides = append(overrides, extraEnv...)
		cmd.Env = mergeEnv(os.Environ(), overrides, true)
	}

	cmd.Stdin = nil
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
