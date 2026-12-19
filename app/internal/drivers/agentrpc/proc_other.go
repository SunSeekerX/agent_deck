//go:build !windows

package agentrpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	envscan "agent_deck/internal/core/env"
)

type managedProc struct {
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stderrPipe io.ReadCloser
	stderrBuf  *stderrRing

	cmd        *exec.Cmd
	pgid       int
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
	p.closeOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		select {
		case <-p.exitDone:
		case <-time.After(200 * time.Millisecond):
			if p.pgid > 0 {
				_ = syscall.Kill(-p.pgid, syscall.SIGTERM)
			} else if p.cmd != nil && p.cmd.Process != nil {
				_ = p.cmd.Process.Signal(syscall.SIGTERM)
			}
			select {
			case <-p.exitDone:
			case <-time.After(500 * time.Millisecond):
				if p.pgid > 0 {
					_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
				} else if p.cmd != nil && p.cmd.Process != nil {
					_ = p.cmd.Process.Kill()
				}
				select {
				case <-p.exitDone:
				case <-time.After(time.Second):
				}
			}
		}
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
		if p.stderrPipe != nil {
			_ = p.stderrPipe.Close()
		}
		select {
		case <-p.stderrDone:
		case <-time.After(500 * time.Millisecond):
		}
	})
	return nil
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

	env = effectiveEnv(env)
	var targetDir string
	if strings.TrimSpace(workDir) != "" {
		var err error
		targetDir, err = envscan.TranslatePathForEnv(workDir, env)
		if err != nil {
			return nil, fmt.Errorf("agentrpc: translate workdir: %w", err)
		}
	}

	cmd := exec.Command(bin, args...)
	if targetDir != "" {
		cmd.Dir = targetDir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if len(extraEnv) > 0 {
		cmd.Env = mergeUnixEnv(os.Environ(), extraEnv)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("agentrpc: start process %q: %w", bin, err)
	}

	pgid := 0
	if cmd.Process != nil {
		if g, gerr := syscall.Getpgid(cmd.Process.Pid); gerr == nil && g > 0 {
			pgid = g
		} else {
			pgid = cmd.Process.Pid
		}
	}

	mp := &managedProc{
		stdin:      stdin,
		stdout:     stdout,
		stderrPipe: stderr,
		stderrBuf:  newStderrRing(8192),
		cmd:        cmd,
		pgid:       pgid,
		stderrDone: make(chan struct{}),
		exitDone:   make(chan struct{}),
	}

	go func() {
		defer close(mp.stderrDone)
		_, _ = io.Copy(mp.stderrBuf, stderr)
	}()
	go func() {
		defer close(mp.exitDone)
		_ = cmd.Wait()
	}()

	return mp, nil
}

func mergeUnixEnv(base []string, extra map[string]string) []string {
	merged := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, override := extra[k]; override {
				continue
			}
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
	return merged
}
