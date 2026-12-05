//go:build windows

package termkit

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

// 由外层带总超时的 Job Object 托管 go test，覆盖 Shell 及原生命令子进程。
func TestServicePowerShellMultilineExitRegression(t *testing.T) {
	for _, shell := range []string{"powershell.exe", "pwsh.exe"} {
		t.Run(shell, func(t *testing.T) {
			program, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s unavailable: %v", shell, err)
			}
			for _, tc := range []struct {
				name    string
				command string
				code    int
				output  string
			}{
				{"normal", "Write-Output 'service_ok'", 0, "service_ok"},
				{"trailing_comment", "Write-Output 'service_ok' # trailing comment", 0, "service_ok"},
				{"multiline_trailing_comments", "$message = 'service_ok' # first line\nWrite-Output $message\n# final comment\n\n", 0, "service_ok"},
				{"multiline_crlf", "$message = 'service_ok'\r\nWrite-Output $message # trailing comment\r\n", 0, "service_ok"},
				{"script_exit_zero", "Write-Output 'service_ok'\nexit 0 # trailing comment", 0, "service_ok"},
				{"script_exit_nonzero", "Write-Output 'service_exit'\nexit 23 # trailing comment", 23, "service_exit"},
				{"native_failure", "cmd.exe /d /c exit 42", 42, ""},
				{"native_failure_comment", "cmd.exe /d /c exit 42 # trailing comment", 42, ""},
				{"script_error", "Write-Error 'service_boom' -ErrorAction Stop", 1, "service_boom"},
				{"script_error_comment", "Write-Error 'service_boom' -ErrorAction Stop # trailing comment", 1, "service_boom"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					spec := BuildLaunchSpecWithOptions(Profile{Kind: "windows", Program: program}, t.TempDir(), tc.command,
						envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{ExitOnComplete: true, StrictWorkDir: true})
					wrapped := spec.Command[len(spec.Command)-1]
					if !strings.Contains(wrapped, "\n"+strings.TrimSpace(tc.command)+"\n}\n") {
						t.Fatalf("command must be enclosed on separate lines: %q", wrapped)
					}
					ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					args := append([]string{"-NoProfile", "-NonInteractive"}, spec.Command[1:]...)
					cmd := exec.CommandContext(ctx, spec.Command[0], args...)
					cmd.Dir = spec.Dir
					cmd.WaitDelay = 2 * time.Second
					output, err := cmd.CombinedOutput()
					if ctx.Err() != nil {
						t.Fatalf("shell timed out: %v\n%s", ctx.Err(), output)
					}
					code := 0
					if err != nil {
						var exitErr *exec.ExitError
						if !errors.As(err, &exitErr) {
							t.Fatalf("shell execution failed: %v\n%s", err, output)
						}
						code = exitErr.ExitCode()
					}
					if code != tc.code || !strings.Contains(string(output), tc.output) {
						t.Fatalf("exit = %d, want %d; output = %s, want substring %q", code, tc.code, output, tc.output)
					}
				})
			}
		})
	}
}
