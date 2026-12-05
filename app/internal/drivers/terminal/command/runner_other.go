//go:build !windows

package shellcmd

import (
	"fmt"
	"os/exec"
)

func bootstrapPowerShell() (string, error) {
	return "", fmt.Errorf("Windows shell bootstrap is unavailable")
}

func runScript(payload, string) error                                { return fmt.Errorf("Windows command runner is unavailable") }
func runBound(_ []string, bound []string, _ payload, _ string) error { return runNative(bound) }
func runNative(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("empty command")
	}
	return attach(exec.Command(argv[0], argv[1:]...))
}
