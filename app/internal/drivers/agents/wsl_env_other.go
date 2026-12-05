//go:build !windows

package registry

import "agent_deck/internal/core/env"

func probeLiveWSLEnv(env envscan.Environment) map[string]string {
	return nil
}
