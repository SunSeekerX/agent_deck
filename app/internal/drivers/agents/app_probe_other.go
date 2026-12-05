//go:build !windows

package registry

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"agent_deck/internal/core/env"
)

type installedDesktopSnapshot struct{}

func snapshotInstalledDesktopApps() *installedDesktopSnapshot {
	return &installedDesktopSnapshot{}
}

func probeDesktopAppExe(candidateID string, _ []int, _ *installedDesktopSnapshot) (string, string) {
	if runtime.GOOS != "darwin" {
		return "", ""
	}
	apps := map[string]struct {
		display string
		bundle  string
	}{
		"claude_desktop":       {"Claude Desktop", "Claude.app"},
		"cursor":               {"Cursor", "Cursor.app"},
		"kiro":                 {"Kiro", "Kiro.app"},
		"antigravity":          {"Antigravity", "Antigravity.app"},
		"windsurf":             {"Windsurf", "Windsurf.app"},
		"zed":                  {"Zed", "Zed.app"},
		"workbuddy":            {"WorkBuddy", "WorkBuddy.app"},
		"zcode":                {"ZCode", "ZCode.app"},
		"opencode":             {"OpenCode", "OpenCode.app"},
		"goose":                {"Goose", "Goose.app"},
		"host_vscode":          {"VS Code", "Visual Studio Code.app"},
		"host_vscode_insiders": {"VS Code Insiders", "Visual Studio Code - Insiders.app"},
	}
	entry, ok := apps[strings.ToLower(strings.TrimSpace(candidateID))]
	if !ok {
		return "", ""
	}
	home, _ := os.UserHomeDir()
	for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
		p := filepath.Join(root, entry.bundle)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p, entry.display
		}
	}
	return "", ""
}

func probeAgentInstallRuntime(
	env envscan.Environment,
	spec AgentSpec,
	files []DiscoveredFile,
	_ string,
	_ []int,
	isHostEnv bool,
	_ map[string][]int,
	appSnap *installedDesktopSnapshot,
) installProbeResult {
	var res installProbeResult
	isExt := strings.EqualFold(strings.TrimSpace(spec.Category), "Extension")
	if isHostEnv {
		if isExt {
			res.AppExePath, res.AppDisplayName = probeDesktopAppExe("host_vscode", nil, appSnap)
			res.HasDesktopApp = res.AppExePath != ""
		} else {
			res.AppExePath, res.AppDisplayName = probeDesktopAppExe(spec.ID, nil, appSnap)
			res.HasDesktopApp = res.AppExePath != ""
		}
		if cmd := strings.TrimSpace(spec.CLICommand); cmd != "" {
			if p, err := exec.LookPath(cmd); err == nil {
				if editorLauncherOnlyAgents[strings.ToLower(spec.ID)] && res.HasDesktopApp && !hasExistingFileRole(files, "cli_config") {
					res.HasCLI = false
				} else {
					res.HasCLI = true
					res.CLIPath = p
				}
			}
		}
	} else if env.Kind == envscan.KindWSL {
		if p := probeWSLCLIPath(env, spec.CLICommand); p != "" {
			res.HasCLI = true
			res.CLIPath = p
		}
	} else if env.Kind == envscan.KindSSH && strings.TrimSpace(spec.CLICommand) != "" {
		res.HasCLI = true
	}
	res.Kind = classifyInstallKind(spec, res.HasDesktopApp, res.HasCLI)
	return res
}

// RefreshAgentDesktopVersion 非 Windows 平台占位实现
func RefreshAgentDesktopVersion(_ *DiscoveredAgent) {}
