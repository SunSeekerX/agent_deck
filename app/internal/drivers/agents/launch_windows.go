//go:build windows

package registry

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// LaunchDesktopApp 非阻塞启动本机已安装的桌面软件或 IDE（如 Cursor / Kiro / VS Code / Claude Desktop）
func LaunchDesktopApp(exePath, workDir string) error {
	return LaunchDesktopAppWithEnv(exePath, workDir, nil)
}

// LaunchDesktopAppWithEnv 非阻塞启动桌面软件或 IDE，并可选向子进程注入临时运行时环境变量（如 Zed/Dyad 的 RELAY_API_KEY）。
// 自动兼容 Windows MSIX 封装应用（shell:AppsFolder、WindowsApps 执行别名与 PackageFamilyName 唤醒）。
func LaunchDesktopAppWithEnv(exePath, workDir string, extraEnv map[string]string) error {
	raw := strings.TrimSpace(exePath)
	if raw == "" {
		return i18n.NewError("t_err_launch_exe_empty", "Desktop executable path is empty", nil, nil)
	}
	// 直接支持 shell:AppsFolder\<PackageFamilyName>!<AppId> 形式唤醒 MSIX/UWP 桌面端
	if strings.HasPrefix(strings.ToLower(raw), "shell:appsfolder\\") {
		cmd := exec.Command("explorer.exe", raw)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("launch packaged app %s: %w", raw, err)
		}
		return nil
	}
	clean := filepath.Clean(raw)
	if clean == "" || clean == "." {
		return i18n.NewError("t_err_launch_exe_empty", "Desktop executable path is empty", nil, nil)
	}
	// 若路径落在 C:\Program Files\WindowsApps\<PackageFullName>\...，直启 exe 往往缺少包身份或被 ACL 拒绝，
	// 优先经由 AppExecutionAlias 或 explorer.exe shell:AppsFolder\<PFN>!App 拉起。
	if pfn := extractPackageFamilyNameFromWindowsAppsPath(clean); pfn != "" {
		if alias := findPreferredWindowsAppAliasForPFN(pfn); alias != "" {
			if err := exec.Command(alias).Start(); err == nil {
				return nil
			}
		}
		if err := exec.Command("explorer.exe", `shell:AppsFolder\`+pfn+"!App").Start(); err == nil {
			return nil
		}
	}
	info, err := os.Stat(clean)
	if err != nil {
		// WindowsApps 下的 AppExecutionAlias 为重解析点，Stat 在部分系统可能报错，回退 Lstat 检查
		if strings.Contains(strings.ToLower(strings.ReplaceAll(clean, `\`, "/")), "/microsoft/windowsapps/") {
			if linfo, lerr := os.Lstat(clean); lerr == nil && !linfo.IsDir() {
				info = linfo
				err = nil
			}
		}
	}
	if err != nil {
		return i18n.NewError("t_err_launch_exe_missing", "Desktop executable not found: {path}", i18n.Args{"path": clean}, err)
	}
	if info.IsDir() {
		return i18n.NewError("t_err_launch_exe_is_dir", "Target path is a directory, not an executable: {path}", i18n.Args{"path": clean}, nil)
	}
	cmd := exec.Command(clean)
	if len(extraEnv) > 0 {
		envList := os.Environ()
		for k, v := range extraEnv {
			if tk := strings.TrimSpace(k); tk != "" {
				envList = append(envList, tk+"="+sanitizeEnvValue(v))
			}
		}
		cmd.Env = envList
	}
	if dir := strings.TrimSpace(workDir); dir != "" && !envscan.IsWSLPath(dir) {
		if dInfo, derr := os.Stat(dir); derr == nil && dInfo.IsDir() {
			cmd.Dir = filepath.Clean(dir)
		}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch desktop app %s: %w", clean, err)
	}
	return nil
}

// extractPackageFamilyNameFromWindowsAppsPath 从 C:\Program Files\WindowsApps\<Name>_<Ver>_<Arch>_<Res>_<PubId>\... 推导 PackageFamilyName。
func extractPackageFamilyNameFromWindowsAppsPath(exePath string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(exePath), `\`, "/")
	low := strings.ToLower(norm)
	const marker = "/program files/windowsapps/"
	idx := strings.Index(low, marker)
	if idx < 0 {
		return ""
	}
	rest := norm[idx+len(marker):]
	pkgDir, _, _ := strings.Cut(rest, "/")
	return packageFullNameToFamilyName(pkgDir)
}

func packageFullNameToFamilyName(fullName string) string {
	s := strings.TrimSpace(fullName)
	if s == "" {
		return ""
	}
	first := strings.IndexByte(s, '_')
	last := strings.LastIndexByte(s, '_')
	if first <= 0 || last <= first || last+1 >= len(s) {
		return ""
	}
	name := s[:first]
	pubID := s[last+1:]
	if len(pubID) < 8 || strings.ContainsAny(name, `/\ `) || strings.ContainsAny(pubID, `/\ `) {
		return ""
	}
	return name + "_" + pubID
}

func findPreferredWindowsAppAliasForPFN(pfn string) string {
	low := strings.ToLower(strings.TrimSpace(pfn))
	switch {
	case strings.HasPrefix(low, "openai.codex_"):
		return findWindowsAppAlias("chatgpt-desktop.exe")
	case strings.HasPrefix(low, "claude_"):
		return findWindowsAppAlias("claude.exe")
	default:
		return ""
	}
}
