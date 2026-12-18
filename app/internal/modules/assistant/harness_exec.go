package assistant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	defaultExecTimeout = 30 * time.Second
	maxExecTimeout     = 120 * time.Second
	defaultExecMaxOut  = 32 << 10
	maxExecCommandLen  = 8192
)

// ExecRequest describes a bounded local shell command executed by the Harness.
type ExecRequest struct {
	Command string
	WorkDir string
	Shell   string
	Timeout time.Duration
	MaxOut  int
	Env     []string
}

// ExecResult contains bounded command output and termination metadata.
type ExecResult struct {
	Stdout     string
	Stderr     string
	ExitCode   int
	TimedOut   bool
	Truncated  bool
	DurationMs int64
}

// ExecError reports a non-zero exit status or timeout from a bounded command execution.
// Callers still receive the populated ExecResult alongside this error.
type ExecError struct {
	ExitCode int
	TimedOut bool
	Err      error
}

func (e *ExecError) Error() string {
	if e == nil {
		return ""
	}
	if e.TimedOut {
		if e.Err != nil {
			return fmt.Sprintf("command timed out: %v", e.Err)
		}
		return "command timed out"
	}
	if e.Err != nil {
		return fmt.Sprintf("command exited with code %d: %v", e.ExitCode, e.Err)
	}
	return fmt.Sprintf("command exited with code %d", e.ExitCode)
}

func (e *ExecError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func normalizeExecRequest(req ExecRequest) (ExecRequest, error) {
	req.Command = strings.TrimSpace(req.Command)
	if req.Command == "" || len(req.Command) > maxExecCommandLen || !utf8.ValidString(req.Command) || strings.IndexByte(req.Command, 0) >= 0 {
		return ExecRequest{}, ErrInput
	}
	if req.Timeout <= 0 {
		req.Timeout = defaultExecTimeout
	}
	if req.Timeout > maxExecTimeout {
		req.Timeout = maxExecTimeout
	}
	if req.MaxOut <= 0 || req.MaxOut > defaultExecMaxOut {
		req.MaxOut = defaultExecMaxOut
	}
	if req.WorkDir != "" {
		if !filepath.IsAbs(req.WorkDir) {
			return ExecRequest{}, ErrScope
		}
		info, err := os.Stat(req.WorkDir)
		if err != nil || !info.IsDir() {
			return ExecRequest{}, ErrFile
		}
	} else {
		req.WorkDir = os.TempDir()
	}
	req.Shell = strings.ToLower(strings.TrimSpace(req.Shell))
	switch req.Shell {
	case "", "auto", "cmd", "powershell", "sh":
	default:
		return ExecRequest{}, ErrInput
	}
	return req, nil
}

// execBoundedCommand runs a single bounded command with child-tree cleanup on timeout or cancel.
func execBoundedCommand(ctx context.Context, req ExecRequest) (ExecResult, error) {
	norm, err := normalizeExecRequest(req)
	if err != nil {
		return ExecResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExecResult{}, err
	}
	return runPlatformCommand(ctx, norm)
}

// cappedBuffer stores up to limit bytes while draining further writes so children never block on pipes.
type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.limit - c.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = c.buf.Write(p)
		} else {
			_, _ = c.buf.Write(p[:rem])
			c.truncated = true
		}
	} else if len(p) > 0 {
		c.truncated = true
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *cappedBuffer) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

func formatExecResult(res ExecResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "exit_code: %d\nduration_ms: %d", res.ExitCode, res.DurationMs)
	if res.TimedOut {
		b.WriteString("\ntimed_out: true")
	}
	if res.Truncated {
		b.WriteString("\ntruncated: true")
	}
	if s := strings.ToValidUTF8(strings.TrimRight(res.Stdout, "\r\n"), "\ufffd"); s != "" {
		b.WriteString("\n--- stdout ---\n")
		b.WriteString(s)
	}
	if s := strings.ToValidUTF8(strings.TrimRight(res.Stderr, "\r\n"), "\ufffd"); s != "" {
		b.WriteString("\n--- stderr ---\n")
		b.WriteString(s)
	}
	return b.String()
}

// isDangerousCommand flags destructive or high-impact shell commands for prominent approval warnings.
func isDangerousCommand(cmd string) bool {
	low := " " + strings.ToLower(strings.Join(strings.Fields(cmd), " ")) + " "
	patterns := []string{
		" rm -rf ", " rm -fr ", " rm -r ", " rmdir /s", " rd /s", " del /f", " del /s", " erase /f",
		" remove-item ", " format ", " diskpart", " bcdedit", " shutdown ", " restart-computer",
		" reg delete ", " reg add ", " net user ", " takeown ", " icacls ",
		" git push --force", " git push -f", " git reset --hard", " git clean -fd", " git clean -fx",
		" drop table ", " drop database ", " truncate table ",
		" | sh", " | bash", " | powershell", " | pwsh", " | iex", " invoke-expression ",
		" mkfs", " dd if=", ":(){",
	}
	for _, pat := range patterns {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}

// isSafeReadOnlyCommand returns true only for single simple inspection commands with zero shell metacharacters.
func isSafeReadOnlyCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" || strings.ContainsAny(trimmed, "|;&><`\n\r$()") {
		return false
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	first := strings.ToLower(fields[0])
	switch first {
	case "pwd", "whoami", "ls", "dir", "hostname", "date", "ver":
		return true
	case "git":
		if len(fields) < 2 {
			return false
		}
		switch strings.ToLower(fields[1]) {
		case "status", "log", "diff", "show", "branch", "tag", "rev-parse", "remote", "describe":
			return !strings.Contains(strings.ToLower(trimmed), " -d ") &&
				!strings.Contains(strings.ToLower(trimmed), " -D ") &&
				!strings.Contains(strings.ToLower(trimmed), " --delete") &&
				!strings.Contains(strings.ToLower(trimmed), " set-url")
		}
	case "go":
		if len(fields) >= 2 {
			switch strings.ToLower(fields[1]) {
			case "version", "env", "list", "doc":
				return true
			}
		}
	case "node", "npm", "pnpm", "python", "python3", "rustc", "cargo", "java":
		if len(fields) == 2 && (fields[1] == "-v" || fields[1] == "-V" || fields[1] == "--version") {
			return true
		}
	}
	return false
}

func isExecNotFound(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
