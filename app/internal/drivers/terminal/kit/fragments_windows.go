//go:build windows

package termkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DiscoverWTFragments 只读扫描 Windows Terminal JSON Fragment Extensions：
//   - %PROGRAMDATA%\Microsoft\Windows Terminal\Fragments\<app>\*.json
//   - %LOCALAPPDATA%\Microsoft\Windows Terminal\Fragments\<app>\*.json（用户级优先覆盖系统级）
//
// 严格忽略 Fragment 中的 keybindings，并拒绝 UNC 远程路径。
func DiscoverWTFragments() ([]Profile, map[string]ProfilePatch, []ColorScheme) {
	var roots []string
	if programData := strings.TrimSpace(os.Getenv("PROGRAMDATA")); programData != "" && !isUNCPath(programData) {
		roots = append(roots, filepath.Join(programData, "Microsoft", "Windows Terminal", "Fragments"))
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" && !isUNCPath(localAppData) {
		roots = append(roots, filepath.Join(localAppData, "Microsoft", "Windows Terminal", "Fragments"))
	}
	if len(roots) == 0 {
		return nil, nil, nil
	}
	return discoverWTFragmentsInRoots(roots, os.LookupEnv)
}

// DiscoverPowerShellCorePaths 多渠道探测本机 PowerShell Core (pwsh.exe) 安装路径，
// 覆盖 PATH、%ProgramFiles%\PowerShell\*、%ProgramFiles(x86)%\PowerShell\*、
// %USERPROFILE%\.dotnet\tools 与 %USERPROFILE%\scoop\shims，按版本降序去重。
func DiscoverPowerShellCorePaths() []string {
	lookPath, _ := exec.LookPath("pwsh.exe")
	return discoverPowerShellCorePathsFrom(
		lookPath,
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("USERPROFILE"),
	)
}

// DiscoverVisualStudioProfiles 自动探测本机 Visual Studio 最新实例并生成
// Developer Command Prompt 与 Developer PowerShell 两条开箱即用 Profile（均保持当前工作目录）。
func DiscoverVisualStudioProfiles() []Profile {
	roots := []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
	}
	cmdExe := resolveWindowsProgram("cmd.exe")
	psExe := ""
	if pwshs := DiscoverPowerShellCorePaths(); len(pwshs) > 0 {
		psExe = pwshs[0]
	} else {
		psExe = resolveWindowsProgram("powershell.exe")
	}
	return discoverVisualStudioProfilesInRoots(roots, cmdExe, psExe)
}

// DiscoverOpenSSHProfiles 只读解析 %USERPROFILE%\.ssh\config 与 %PROGRAMDATA%\ssh\ssh_config，
// 为不含通配符 (* / ?) 的具体 Host 条目生成基于本机 ssh.exe 的动态终端 Profile。
func DiscoverOpenSSHProfiles() []Profile {
	sshExe := findWindowsOpenSSHExe()
	if sshExe == "" {
		return nil
	}
	var files []string
	if userProfile := strings.TrimSpace(os.Getenv("USERPROFILE")); userProfile != "" && !isUNCPath(userProfile) {
		files = append(files, filepath.Join(userProfile, ".ssh", "config"))
	}
	if programData := strings.TrimSpace(os.Getenv("PROGRAMDATA")); programData != "" && !isUNCPath(programData) {
		files = append(files, filepath.Join(programData, "ssh", "ssh_config"))
	}
	if len(files) == 0 {
		return nil
	}
	return discoverOpenSSHProfilesFromFiles(files, sshExe)
}

func findWindowsOpenSSHExe() string {
	if p, err := exec.LookPath("ssh.exe"); err == nil && strings.TrimSpace(p) != "" {
		return p
	}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" && !isUNCPath(sysRoot) {
		cand := filepath.Join(sysRoot, "System32", "OpenSSH", "ssh.exe")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}
