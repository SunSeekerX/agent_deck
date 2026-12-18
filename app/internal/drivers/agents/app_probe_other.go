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
		"codex_desktop":        {"Codex Desktop", "Codex.app"},
		"cursor":               {"Cursor IDE", "Cursor.app"},
		"kiro":                 {"Kiro IDE", "Kiro.app"},
		"antigravity":          {"Antigravity IDE", "Antigravity.app"},
		"windsurf":             {"Windsurf", "Windsurf.app"},
		"zed":                  {"Zed", "Zed.app"},
		"workbuddy":            {"WorkBuddy", "WorkBuddy.app"},
		"zcode":                {"ZCode Desktop", "ZCode.app"},
		"opencode_desktop":     {"OpenCode Desktop", "OpenCode.app"},
		"goose_desktop":        {"Goose Desktop", "Goose.app"},
		"openclaw_desktop":     {"OpenClaw Desktop", "OpenClaw.app"},
		"trae":                 {"Trae IDE", "Trae.app"},
		"qoder":                {"Qoder IDE", "Qoder.app"},
		"jetbrains":            {"JetBrains IDE", "IntelliJ IDEA.app"},
		"warp":                 {"Warp", "Warp.app"},
		"dyad":                 {"Dyad", "Dyad.app"},
		"mimo_desktop":         {"MiMo Desktop", "MiMo.app"},
		"void":                 {"Void Editor", "Void.app"},
		"zeroclaw_desktop":     {"ZeroClaw Desktop", "ZeroClaw.app"},
		"chatbox":              {"Chatbox", "Chatbox.app"},
		"cherry_studio":        {"Cherry Studio", "Cherry Studio.app"},
		"lobehub":              {"LobeHub", "LobeHub.app"},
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
	_ []DiscoveredFile,
	_ string,
	_ []int,
	isHostEnv bool,
	_ map[string][]int,
	appSnap *installedDesktopSnapshot,
) installProbeResult {
	var res installProbeResult
	isExt := strings.EqualFold(strings.TrimSpace(spec.Category), "Extension")
	isDeskOrIDE := isDesktopOrIDECategory(spec.Category)
	if isHostEnv {
		if isExt {
			res.AppExePath, res.AppDisplayName = probeDesktopAppExe("host_vscode", nil, appSnap)
			res.HasDesktopApp = res.AppExePath != ""
		} else if isDeskOrIDE {
			res.AppExePath, res.AppDisplayName = probeDesktopAppExe(spec.ID, nil, appSnap)
			res.HasDesktopApp = res.AppExePath != ""
		}
		if !isDeskOrIDE {
			for _, cmd := range specCLICommands(spec) {
				if p, err := exec.LookPath(cmd); err == nil {
					res.HasCLI = true
					res.CLIPath = p
					break
				}
			}
		}
	} else if env.Kind == envscan.KindWSL {
		if !isDeskOrIDE && len(specCLICommands(spec)) > 0 {
			if p := probeWSLCLIPathForSpec(env, spec); p != "" {
				res.HasCLI = true
				res.CLIPath = p
			}
		}
	} else if env.Kind == envscan.KindSSH && !isDeskOrIDE && len(specCLICommands(spec)) > 0 {
		res.HasCLI = true
	}
	res.Kind = classifyInstallKind(spec, res.HasDesktopApp, res.HasCLI)
	return res
}

// RefreshAgentDesktopVersion 非 Windows 平台占位实现
func RefreshAgentDesktopVersion(_ *DiscoveredAgent) {}

// RefreshAgentDesktopVersionsBatch 非 Windows 平台占位实现
func RefreshAgentDesktopVersionsBatch(_ []DiscoveredAgent) {}
