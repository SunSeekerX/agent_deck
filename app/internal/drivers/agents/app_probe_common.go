package registry

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent_deck/internal/core/env"
)

type installProbeResult struct {
	Kind           InstallKind
	HasDesktopApp  bool
	AppExePath     string
	AppDisplayName string
	AppVersion     string
	HasCLI         bool
	CLIPath        string
}

// editorLauncherOnlyAgents 标识主命令仅用于唤起桌面编辑器窗口（而非独立交互式终端 Agent）的 IDE，
// 避免仅因为 PATH 中存在 cursor.cmd / zed.exe 就把纯 IDE 误标为「软件 + CLI」。
var editorLauncherOnlyAgents = map[string]bool{
	"cursor":   true,
	"zed":      true,
	"windsurf": true,
}

func classifyInstallKind(spec AgentSpec, hasDesktop, hasCLI bool) InstallKind {
	cat := strings.ToLower(strings.TrimSpace(spec.Category))
	if cat == "extension" {
		return InstallKindExtension
	}
	if hasDesktop && hasCLI {
		return InstallKindHybrid
	}
	if hasDesktop {
		if cat == "ide" {
			return InstallKindIDE
		}
		return InstallKindDesktop
	}
	if hasCLI {
		return InstallKindCLI
	}
	switch cat {
	case "cli":
		return InstallKindCLI
	case "ide":
		return InstallKindIDE
	case "desktop":
		return InstallKindDesktop
	case "extension":
		return InstallKindExtension
	case "agent":
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindDesktop
	case "custom":
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindUnknown
	default:
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindUnknown
	}
}

// probeWSLCLIPath 纯 Go 通过 WSL UNC 路径探测常见用户/系统 bin 目录中的 CLI 二进制（零子进程开销）
func probeWSLCLIPath(env envscan.Environment, cliCmd string) string {
	cmd := strings.TrimSpace(cliCmd)
	if cmd == "" || env.Kind != envscan.KindWSL {
		return ""
	}
	if root := wslUNCRootFromHome(env.HomeDir); root != "" {
		if lookup := buildWSLEnvLookup(env); lookup != nil {
			for _, dir := range strings.Split(lookup("PATH"), ":") {
				if !strings.HasPrefix(dir, "/") {
					continue
				}
				candidate := filepath.Join(root, filepath.FromSlash(dir), cmd)
				if isRegularFile(candidate) {
					return candidate
				}
			}
		}
	}
	candidates := []string{
		env.JoinHome(".gemini", "antigravity-cli", "bin", cmd),
		env.JoinHome(".local", "bin", cmd),
		env.JoinHome(".grok", "bin", cmd),
		env.JoinHome(".opencode", "bin", cmd),
		env.JoinHome(".npm-global", "bin", cmd),
		env.JoinHome(".local", "share", "pnpm", cmd),
		env.JoinHome(".volta", "bin", cmd),
		env.JoinHome(".bun", "bin", cmd),
		env.JoinHome(".cargo", "bin", cmd),
		env.JoinHome("go", "bin", cmd),
	}
	if nodeBin := preferredWSLNodeBin(env); nodeBin != "" {
		candidates = append([]string{filepath.Join(nodeBin, cmd)}, candidates...)
	}

	if distro := strings.TrimSpace(env.Distro); distro != "" {
		root := `\\wsl.localhost\` + distro
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(env.HomeDir)), `\\wsl$\`) {
			root = `\\wsl$\` + distro
		}
		candidates = append(candidates,
			filepath.Join(root, "usr", "local", "bin", cmd),
			filepath.Join(root, "usr", "bin", cmd),
		)
	}
	for _, cand := range candidates {
		if isRegularFile(cand) {
			return cand
		}
	}
	return ""
}

func isRegularFile(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	info, err := os.Stat(trimmed)
	return err == nil && !info.IsDir()
}

func hasExistingFileRole(files []DiscoveredFile, role string) bool {
	for _, f := range files {
		if strings.EqualFold(f.Spec.Role, role) && f.Exists {
			return true
		}
	}
	return false
}

func preferredWSLNodeBin(env envscan.Environment) string {
	aliasRoot := env.JoinHome(".nvm", "alias")
	value := "default"
	seen := map[string]bool{}
	for i := 0; i < 8 && !seen[value]; i++ {
		seen[value] = true
		if strings.Contains(value, "..") || filepath.IsAbs(value) || strings.Contains(value, ":") {
			break
		}
		raw, err := os.ReadFile(filepath.Join(aliasRoot, filepath.FromSlash(value)))
		if err != nil {
			break
		}
		value = strings.TrimSpace(string(raw))
	}
	prefix := strings.TrimPrefix(value, "v")
	if prefix != "" && prefix[0] >= '0' && prefix[0] <= '9' {
		matches, _ := filepath.Glob(env.JoinHome(".nvm", "versions", "node", "v*", "bin"))
		sort.Slice(matches, func(i, j int) bool {
			a, b := filepath.Base(filepath.Dir(matches[i])), filepath.Base(filepath.Dir(matches[j]))
			cmp, _ := CompareAgentVersions(a, b)
			return cmp > 0
		})
		for _, bin := range matches {
			version := strings.TrimPrefix(filepath.Base(filepath.Dir(bin)), "v")
			if version == prefix || strings.HasPrefix(version, prefix+".") {
				return bin
			}
		}
	}
	for _, rel := range [][]string{{".local", "share", "fnm", "aliases", "default", "bin"}, {".local", "share", "fnm", "aliases", "default", "installation", "bin"}} {
		bin := env.JoinHome(rel...)
		if stat, err := os.Stat(bin); err == nil && stat.IsDir() {
			return bin
		}
	}
	return ""
}
