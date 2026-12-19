//go:build !windows

package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// runGitWithEnv executes git with additional environment overrides (such as GIT_INDEX_FILE).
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
	cmd.Stdin = nil
	overrides := make([]string, 0, len(extraEnv)+2)
	overrides = append(overrides, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	overrides = append(overrides, extraEnv...)
	cmd.Env = mergeEnv(os.Environ(), overrides, false)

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
