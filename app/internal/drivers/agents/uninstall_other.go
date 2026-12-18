//go:build !windows

package registry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
)

func recycleFileBestEffort(_ string) error {
	return errors.New("recycle bin is only supported on Windows")
}

func inspectAgentInstallLocations(_ context.Context, ag DiscoveredAgent, us contract.UninstallSpec) ([]AgentInstallLocation, error) {
	cmds := specCLICommands(ag.Spec)
	if len(cmds) == 0 && strings.TrimSpace(ag.CLIPath) == "" {
		return nil, nil
	}
	var dirs []string
	seenDir := map[string]bool{}
	addDir := func(d string) {
		if strings.TrimSpace(d) == "" {
			return
		}
		clean := filepath.Clean(d)
		if !seenDir[clean] {
			seenDir[clean] = true
			dirs = append(dirs, clean)
		}
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		addDir(d)
	}
	addDir(ag.Env.JoinHome(".local", "bin"))
	addDir(ag.Env.JoinHome(".grok", "bin"))
	addDir(ag.Env.JoinHome(".opencode", "bin"))
	addDir(ag.Env.JoinHome(".bun", "bin"))
	addDir(ag.Env.JoinHome(".local", "share", "pnpm"))

	defaultPath := ""
	for _, cmd := range cmds {
		if p, err := exec.LookPath(cmd); err == nil {
			defaultPath = filepath.Clean(p)
			break
		}
	}

	var locs []AgentInstallLocation
	seen := map[string]bool{}
	inspectOne := func(p string) {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" || seen[clean] || !isRegularFile(clean) {
			return
		}
		seen[clean] = true
		real, err := evalSymlinksOrClean(clean)
		if err != nil || real == "" {
			real = clean
		}
		loc := AgentInstallLocation{
			ID:        "cli:" + clean,
			Kind:      "cli",
			Path:      clean,
			RealPath:  real,
			IsDefault: defaultPath != "" && clean == defaultPath,
		}
		if pkg, prefix, ok := verifyNPMPrefixForLayout(us.NPMPackages, clean, real, false); ok {
			cmd := fmt.Sprintf("npm uninstall -g --prefix %s %s", shSingleQuote(prefix), shSingleQuote(pkg))
			loc.Channel = "npm"
			loc.SourceLabel = "npm (" + pkg + ")"
			loc.Plan = &AgentUninstallPlan{
				AgentID:          ag.Spec.ID,
				EnvID:            ag.Env.ID,
				EnvKind:          ag.Env.Kind,
				Kind:             "cli",
				Channel:          "npm",
				Path:             clean,
				RealPath:         real,
				Command:          cmd,
				Executable:       "npm",
				Args:             []string{"uninstall", "-g", "--prefix", prefix, pkg},
				CanRunSilent:     true,
				CanRunInTerminal: true,
			}
		} else if us.NativeLayoutKind != "" && isKnownNativeInstall(us.NativeLayoutKind, real) {
			removals := collectNativeRemovalPaths(us.NativeLayoutKind, clean, real, dirs, cmds)
			loc.Channel = "native"
			loc.SourceLabel = "Native Binary"
			loc.Plan = &AgentUninstallPlan{
				AgentID:            ag.Spec.ID,
				EnvID:              ag.Env.ID,
				EnvKind:            ag.Env.Kind,
				Kind:               "cli",
				Channel:            "native",
				Path:               clean,
				RealPath:           real,
				Command:            formatNativeRemovalPreview(removals, false),
				Native:             true,
				NativeRemovalPaths: removals,
				CanRunSilent:       true,
			}
		} else {
			loc.Channel = "unknown"
			loc.SourceLabel = "Unverified Location"
			loc.UnavailableReason = "Cannot verify installer ownership; use manual uninstall commands"
		}
		locs = append(locs, loc)
	}

	if ag.CLIPath != "" {
		inspectOne(ag.CLIPath)
	}
	for _, dir := range dirs {
		for _, cmd := range cmds {
			inspectOne(filepath.Join(dir, cmd))
		}
	}
	return locs, nil
}

func executeWSLUninstallPlan(_ context.Context, _ AgentUninstallPlan, _ func(string)) error {
	return errors.New("WSL uninstall is only supported on Windows")
}

func executeLocalUninstallPlan(ctx context.Context, plan AgentUninstallPlan, onLine func(string)) error {
	if strings.TrimSpace(plan.Executable) == "" {
		return errors.New("empty uninstall executable")
	}
	cmd := exec.CommandContext(ctx, plan.Executable, plan.Args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		if onLine != nil {
			onLine(strings.TrimSpace(sc.Text()))
		}
	}
	return cmd.Wait()
}

func verifyUninstallPlanRemoved(_ context.Context, plan AgentUninstallPlan) (bool, error) {
	switch plan.Kind {
	case "custom":
		return true, nil
	case "cli":
		if strings.TrimSpace(plan.Path) == "" {
			return false, errors.New("cannot verify CLI removal: empty executable path")
		}
		if err := verifyPathRemoved(plan.Path); err != nil {
			return false, err
		}
		return true, nil
	case "extension":
		extDir := strings.TrimSpace(plan.ExtensionDir)
		if extDir == "" {
			extDir = strings.TrimSpace(plan.Path)
		}
		if extDir == "" {
			return false, errors.New("cannot verify extension removal: empty extension directory")
		}
		if !extensionRemovedFromProfile(plan) {
			return false, fmt.Errorf("extension still registered after uninstall: %s", extDir)
		}
		return true, nil
	case "desktop":
		if p := strings.TrimSpace(plan.Path); p != "" {
			if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
				return false, fmt.Errorf("desktop installation still exists after uninstall: %s", p)
			}
			return true, nil
		}
		return false, errors.New("cannot verify desktop removal: missing target path")
	default:
		return false, fmt.Errorf("cannot verify unknown uninstall plan kind %q", plan.Kind)
	}
}

func extractWSLUserFromEnv(_ envscan.Environment) string {
	return ""
}

func shSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
