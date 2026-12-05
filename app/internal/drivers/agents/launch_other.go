//go:build !windows

package registry

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// LaunchDesktopApp 非阻塞启动桌面软件或 IDE（macOS 支持 .app 束，Linux 直接启动可执行文件）
func LaunchDesktopApp(exePath, workDir string) error {
	return LaunchDesktopAppWithEnv(exePath, workDir, nil)
}

// LaunchDesktopAppWithEnv 非阻塞启动桌面软件或 IDE，并可选注入子进程环境变量
func LaunchDesktopAppWithEnv(exePath, workDir string, extraEnv map[string]string) error {
	clean := filepath.Clean(strings.TrimSpace(exePath))
	if clean == "" || clean == "." {
		return i18n.NewError("t_err_launch_exe_empty", "Desktop executable path is empty", nil, nil)
	}
	info, err := os.Stat(clean)
	if err != nil {
		return i18n.NewError("t_err_launch_exe_missing", "Desktop executable not found: {path}", i18n.Args{"path": clean}, err)
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" && info.IsDir() && strings.HasSuffix(strings.ToLower(clean), ".app") {
		cmd = exec.Command("open", "-a", clean)
	} else if info.IsDir() {
		return i18n.NewError("t_err_launch_exe_is_dir", "Target path is a directory, not an executable: {path}", i18n.Args{"path": clean}, nil)
	} else {
		cmd = exec.Command(clean)
	}
	if len(extraEnv) > 0 {
		envList := os.Environ()
		for k, v := range extraEnv {
			if tk := strings.TrimSpace(k); tk != "" {
				envList = append(envList, tk+"="+sanitizeEnvValue(v))
			}
		}
		cmd.Env = envList
	}
	if dir := strings.TrimSpace(workDir); dir != "" {
		if dInfo, derr := os.Stat(dir); derr == nil && dInfo.IsDir() {
			cmd.Dir = filepath.Clean(dir)
		}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch desktop app %s: %w", clean, err)
	}
	return nil
}
