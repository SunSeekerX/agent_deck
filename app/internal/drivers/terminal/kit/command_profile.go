package termkit

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/env"
)

// SelectCommandProfile uses the already selected profile when one is supplied.
// Parameter contents must never be used to infer or switch a shell.
func SelectCommandProfile(profiles []Profile, requested, preferred string, target envscan.Environment) (Profile, error) {
	if requested != "" {
		for _, p := range profiles {
			if strings.EqualFold(p.ID, requested) {
				return p, nil
			}
		}
		return Profile{}, fmt.Errorf("terminal profile %q is unavailable", requested)
	}
	eligible := func(p Profile) bool {
		wsl := p.Kind == "wsl" || isWSLProgram(p.Program)
		if target.Kind == envscan.KindWindows {
			return !wsl
		}
		if target.Kind == envscan.KindWSL {
			return wsl && (target.Distro == "" || strings.EqualFold(p.Distro, target.Distro))
		}
		return true
	}
	filtered := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		if eligible(p) {
			filtered = append(filtered, p)
		}
	}
	p := MatchProfileForEnv(filtered, preferred, target)
	if p.Program == "" {
		return Profile{}, fmt.Errorf("terminal shell executable is unavailable")
	}
	return p, nil
}

func ShellFamily(program string, isWSL bool) string {
	if isWSL {
		return "bash"
	}
	return detectShellFamily(program)
}
