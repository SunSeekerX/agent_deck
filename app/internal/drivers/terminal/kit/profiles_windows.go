//go:build windows

package termkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
)

// DiscoverProfiles 自动发现本机 Windows Terminal Profiles、系统 Shell 与 WSL 发行版
func DiscoverProfiles(envs []envscan.Environment) ([]Profile, WTSettingsMeta) {
	var result []Profile
	var meta WTSettingsMeta

	// 1. 优先读取本机 Windows Terminal 配置文件（Store 正式版 / Preview / 非打包版）
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		candidates := []string{
			filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState", "settings.json"),
			filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState", "settings.json"),
			filepath.Join(localAppData, "Microsoft", "Windows Terminal", "settings.json"),
			filepath.Join(localAppData, "Microsoft", "Windows Terminal Preview", "settings.json"),
		}
		for _, path := range candidates {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			parsed, parsedMeta, err := ParseWindowsTerminalSettings(string(raw), os.LookupEnv)
			if err != nil || len(parsed) == 0 {
				continue
			}
			parsedMeta.SettingsPath = path
			meta = parsedMeta
			for i := range parsed {
				parsed[i].Program = resolveWindowsProgram(parsed[i].Program)
			}
			result = append(result, parsed...)
			break
		}
	}

	// 记录已存在的 Shell/WSL，避免兜底探测重复追加
	seenShell := map[string]bool{}
	seenDistro := map[string]bool{}
	hasDefault := false
	for _, p := range result {
		if p.IsDefault {
			hasDefault = true
		}
		if p.Kind == "wsl" && p.Distro != "" {
			seenDistro[strings.ToLower(p.Distro)] = true
		} else {
			seenShell[detectShellFamily(p.Program)] = true
		}
	}

	// 2. 兜底补充本机 PowerShell 7 / Windows PowerShell / CMD / Git Bash
	if !seenShell["pwsh"] {
		if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
			result = append(result, Profile{
				ID:       "builtin:pwsh",
				Name:     "PowerShell 7",
				Source:   "builtin",
				Kind:     "windows",
				Program:  pwsh,
				Args:     []string{"-NoLogo"},
				OSFamily: "windows11",
			})
			seenShell["pwsh"] = true
		}
	}
	if !seenShell["powershell"] {
		psPath := resolveWindowsProgram("powershell.exe")
		result = append(result, Profile{
			ID:       "builtin:powershell",
			Name:     "Windows PowerShell",
			Source:   "builtin",
			Kind:     "windows",
			Program:  psPath,
			Args:     []string{"-NoLogo"},
			OSFamily: "windows11",
		})
		seenShell["powershell"] = true
	}
	if !seenShell["cmd"] {
		cmdPath := resolveWindowsProgram("cmd.exe")
		result = append(result, Profile{
			ID:       "builtin:cmd",
			Name:     "命令提示符 (CMD)",
			Source:   "builtin",
			Kind:     "windows",
			Program:  cmdPath,
			OSFamily: "windows11",
		})
		seenShell["cmd"] = true
	}
	if !seenShell["bash"] {
		if gitBash := findGitBashPath(); gitBash != "" {
			result = append(result, Profile{
				ID:       "builtin:git-bash",
				Name:     "Git Bash",
				Source:   "builtin",
				Kind:     "windows",
				Program:  gitBash,
				Args:     []string{"--login", "-i"},
				OSFamily: "windows11",
			})
		}
	}

	// 3. 合并 envscan 已扫描到的全部 WSL 发行版
	for _, env := range envs {
		if env.Kind != envscan.KindWSL || strings.TrimSpace(env.Distro) == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(env.Distro))
		if seenDistro[key] {
			continue
		}
		seenDistro[key] = true
		user := extractWSLUserFromEnv(env)
		args := []string{"-d", env.Distro}
		if user != "" {
			args = append(args, "-u", user)
		}
		result = append(result, Profile{
			ID:       "wsl:" + key,
			Name:     firstNonEmpty(env.Label, "WSL · "+env.Distro),
			Source:   "wsl",
			Kind:     "wsl",
			Program:  "wsl.exe",
			Args:     args,
			Distro:   env.Distro,
			User:     user,
			OSFamily: firstNonEmpty(env.OSFamily, inferOSFamilyFromName(env.Distro)),
		})
	}

	if !hasDefault && len(result) > 0 {
		result[0].IsDefault = true
	}
	return result, meta
}

func resolveWindowsProgram(program string) string {
	p := strings.TrimSpace(program)
	if p == "" {
		return ""
	}
	if strings.ContainsAny(p, `/\`) {
		return p
	}
	if found, err := exec.LookPath(p); err == nil {
		return found
	}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		switch strings.ToLower(p) {
		case "cmd", "cmd.exe":
			cand := filepath.Join(sysRoot, "System32", "cmd.exe")
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		case "powershell", "powershell.exe":
			cand := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	return p
}

func findGitBashPath() string {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"),
	}
	for _, c := range candidates {
		if c != "" {
			if info, err := os.Stat(c); err == nil && !info.IsDir() {
				return c
			}
		}
	}
	return ""
}

func defaultFallbackShell() string {
	if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
		return pwsh
	}
	return resolveWindowsProgram("powershell.exe")
}

func fallbackDefaultProfile() Profile {
	prog := defaultFallbackShell()
	name := "Windows PowerShell"
	if detectShellFamily(prog) == "pwsh" {
		name = "PowerShell 7"
	}
	return Profile{
		ID:        "builtin:default",
		Name:      name,
		Source:    "builtin",
		Kind:      "windows",
		Program:   prog,
		Args:      []string{"-NoLogo"},
		OSFamily:  "windows11",
		IsDefault: true,
	}
}
