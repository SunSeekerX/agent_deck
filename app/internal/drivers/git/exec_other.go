//go:build !windows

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

	"agent_deck/internal/core/env"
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
			hostDir: unixPath,
		}
	}
	return gitTarget{
		isWSL:   false,
		hostDir: filepath.Clean(trimmed),
	}
}

func canRunWSLBatch() bool { return false }

func runWSLScript(_ context.Context, _, _, _ string, _ ...string) (execResult, error) {
	return execResult{exitCode: -1}, fmt.Errorf("wsl batch execution is only supported on windows")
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

	workDir := target.hostDir
	if target.isWSL && target.unixDir != "" {
		workDir = target.unixDir
	}
	if workDir == "" || strings.ContainsAny(workDir, "\x00\r\n") {
		return execResult{}, fmt.Errorf("invalid repository path")
	}

	args := make([]string, 0, len(gitArgs)+5)
	args = append(args, "-C", workDir, "-c", "core.quotepath=false")
	args = append(args, gitArgs...)

	cmd := exec.CommandContext(ctx, "git", args...)
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	} else {
		cmd.Stdin = nil
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")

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
