//go:build !windows

package registry

import (
	"os"

	envscan "agent_deck/internal/core/env"
)

func readWindowsUserAutoCompactEnvState(key string) (existed bool, value string, regType uint32, err error) {
	v, ok := os.LookupEnv(key)
	return ok, v, 1, nil
}

func writeWindowsUserAutoCompactEnvState(key string, existed bool, value string, _ uint32) error {
	if !existed {
		return os.Unsetenv(key)
	}
	return os.Setenv(key, value)
}

func validateWSLShellSyntaxPlatform(_ envscan.Environment, _, _, _ string) error {
	return nil
}
