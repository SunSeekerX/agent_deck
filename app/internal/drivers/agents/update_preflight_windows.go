package registry

import (
	"fmt"
	"path/filepath"
	"strings"

	envscan "agent_deck/internal/core/env"
)

// CheckAgentUpdatePreflight 在 Windows 原地更新 Codex 前确认当前安装目录未被运行中进程占用。
func CheckAgentUpdatePreflight(ag DiscoveredAgent, opt UpdateOption) (AgentUpdatePreflight, error) {
	if !requiresCodexPackageUpdatePreflight(ag, opt) {
		return AgentUpdatePreflight{}, nil
	}
	processes, err := listRelevantProcessesWindows(ag.Env)
	if err != nil {
		return AgentUpdatePreflight{}, fmt.Errorf("inspect Codex processes: %w", err)
	}
	return codexPackageUpdatePreflight(ag.CLIPath, processes)
}

func requiresCodexPackageUpdatePreflight(ag DiscoveredAgent, opt UpdateOption) bool {
	if ag.Env.Kind != envscan.KindWindows || !strings.EqualFold(ag.Spec.ID, "codex") {
		return false
	}
	channel := strings.ToLower(strings.TrimSpace(opt.Channel))
	if channel != "npm" && channel != "pnpm" && channel != "bun" {
		return false
	}
	return strings.EqualFold(DetectInstallChannel(ag), channel)
}

func codexPackageUpdatePreflight(cliPath string, processes []ProcessRecord) (AgentUpdatePreflight, error) {
	cliPath = stripWindowsVerbatimPrefix(strings.TrimSpace(cliPath))
	if cliPath == "" || !filepath.IsAbs(cliPath) {
		return AgentUpdatePreflight{}, fmt.Errorf("Codex CLI installation path is unavailable")
	}
	installRoot := filepath.Dir(cliPath)
	result := AgentUpdatePreflight{}
	for _, process := range processes {
		if !isCodexBinaryName(process.Name) || strings.TrimSpace(process.ExePath) == "" {
			continue
		}
		exePath := stripWindowsVerbatimPrefix(process.ExePath)
		if pathStartsWithDir(exePath, installRoot, true) {
			result.RunningProcessCount++
		}
	}
	return result, nil
}
