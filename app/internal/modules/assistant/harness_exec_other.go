//go:build !windows

package assistant

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func runPlatformCommand(ctx context.Context, req ExecRequest) (ExecResult, error) {
	execCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	cmd := exec.Command("/bin/sh", "-c", req.Command)
	cmd.Dir = req.WorkDir
	cmd.Stdin = nil
	if len(req.Env) > 0 {
		cmd.Env = append(os.Environ(), req.Env...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutBuf := &cappedBuffer{limit: req.MaxOut}
	stderrLimit := req.MaxOut / 2
	if stderrLimit < 4096 {
		stderrLimit = req.MaxOut
	}
	stderrBuf := &cappedBuffer{limit: stderrLimit}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return ExecResult{DurationMs: time.Since(started).Milliseconds()}, err
	}

	pid := cmd.Process.Pid
	stopKill := context.AfterFunc(execCtx, func() {
		if pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	})
	defer stopKill()

	waitErr := cmd.Wait()
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}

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
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code := exitErr.ExitCode()
			res.ExitCode = code
			return res, &ExecError{
				ExitCode: code,
				Err:      waitErr,
			}
		}
		res.ExitCode = -1
		return res, waitErr
	}
	return res, nil
}
