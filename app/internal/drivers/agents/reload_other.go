//go:build !windows

package registry

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agent_deck/internal/core/env"
)

// OpenInExplorer 在非 Windows 平台打开文件管理器定位指定路径（非阻塞）
func OpenInExplorer(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return fmt.Errorf("目标路径不能为空")
	}
	clean := filepath.Clean(trimmed)
	targetDir := clean
	isFile := false
	if info, err := os.Stat(clean); err == nil {
		if !info.IsDir() {
			isFile = true
			targetDir = filepath.Dir(clean)
		}
	} else {
		targetDir = filepath.Dir(clean)
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		if isFile {
			cmd = exec.Command("open", "-R", clean)
		} else {
			cmd = exec.Command("open", targetDir)
		}
	} else {
		cmd = exec.Command("xdg-open", targetDir)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开文件管理器失败: %w", err)
	}
	return nil
}

// OpenURL 使用系统默认浏览器打开 http/https 链接（仅允许标准网页协议）
func OpenURL(rawURL string) error {
	u := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return fmt.Errorf("仅支持打开 http/https 链接: %s", u)
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", u)
	} else {
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开链接失败: %w", err)
	}
	return nil
}

// OpenTerminal 在非 Windows 平台非阻塞启动交互式终端
func OpenTerminal(workDir, command, terminalProfile string, env envscan.Environment) error {
	return OpenTerminalWithEnv(workDir, command, terminalProfile, env, nil)
}

// OpenTerminalWithEnv 在非 Windows 平台非阻塞启动交互式终端并支持覆写子进程环境
func OpenTerminalWithEnv(workDir, command, _ string, env envscan.Environment, processEnv []string) error {
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		workDir = strings.TrimSpace(env.HomeDir)
	}
	command = strings.TrimSpace(command)

	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		parts := []string{}
		if workDir != "" {
			parts = append(parts, "cd "+escapePOSIXSingleQuoted(workDir))
		}
		if command != "" {
			parts = append(parts, command)
		}
		script := strings.Join(parts, " && ")
		appleScript := fmt.Sprintf(`tell application "Terminal" to do script %q`, script)
		cmd = exec.Command("osascript", "-e", appleScript)
	} else {
		shellCmd := command
		if workDir != "" {
			if shellCmd != "" {
				shellCmd = fmt.Sprintf("cd %s && %s; exec ${SHELL:-/bin/bash} -i", escapePOSIXSingleQuoted(workDir), command)
			} else {
				shellCmd = fmt.Sprintf("cd %s && exec ${SHELL:-/bin/bash} -i", escapePOSIXSingleQuoted(workDir))
			}
		} else if shellCmd != "" {
			shellCmd = fmt.Sprintf("%s; exec ${SHELL:-/bin/bash} -i", command)
		} else {
			shellCmd = `exec ${SHELL:-/bin/bash} -i`
		}
		if term, err := exec.LookPath("x-terminal-emulator"); err == nil {
			cmd = exec.Command(term, "-e", "bash", "-lc", shellCmd)
		} else {
			cmd = exec.Command("bash", "-lc", shellCmd)
		}
	}
	if len(processEnv) > 0 {
		cmd.Env = processEnv
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动终端失败: %w", err)
	}
	return nil
}

// OpenInExternalWT 在非 Windows 平台回退调用系统外部终端
func OpenInExternalWT(opts ExternalWTOptions) error {
	return OpenTerminalWithEnv(opts.WorkDir, opts.Command, "auto", opts.Env, opts.ProcessEnv)
}

// DetectRunningProcesses 在 Linux 平台通过 /proc 纯 Go 检测匹配进程 PID（零子进程开销）
func DetectRunningProcesses(names []string) []int {
	if len(names) == 0 {
		return nil
	}
	byName := snapshotRunningProcesses()
	return matchRunningPIDs(byName, names)
}

func snapshotRunningProcesses() map[string][]int {
	if runtime.GOOS != "linux" {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	result := make(map[string][]int, 64)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		if err != nil {
			continue
		}
		comm := strings.ToLower(strings.TrimSpace(string(raw)))
		if comm != "" {
			result[comm] = append(result[comm], pid)
		}
	}
	return result
}

func matchRunningPIDs(byName map[string][]int, names []string) []int {
	if len(byName) == 0 || len(names) == 0 {
		return nil
	}
	seen := make(map[int]bool)
	var pids []int
	for _, raw := range names {
		norm := normalizeProcessName(raw)
		if norm == "" {
			continue
		}
		for _, pid := range byName[norm] {
			if !seen[pid] {
				seen[pid] = true
				pids = append(pids, pid)
			}
		}
		if trimmed := strings.TrimSuffix(norm, ".exe"); trimmed != norm {
			for _, pid := range byName[trimmed] {
				if !seen[pid] {
					seen[pid] = true
					pids = append(pids, pid)
				}
			}
		}
	}
	sort.Ints(pids)
	return pids
}

func matchRunningPIDsForSpec(byName map[string][]int, spec AgentSpec) []int {
	pids := matchRunningPIDs(byName, spec.ProcessNames)
	if !strings.EqualFold(strings.TrimSpace(spec.ID), "cursor_cli") || runtime.GOOS != "linux" {
		return pids
	}
	seen := make(map[int]bool, len(pids))
	for _, pid := range pids {
		seen[pid] = true
	}
	for _, pid := range byName["node"] {
		if seen[pid] {
			continue
		}
		if exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe")); err == nil && isCursorCLIExePath(exe) {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

// GracefulRestartAgent 优雅重启指定 Agent 桌面应用
func GracefulRestartAgent(spec AgentSpec) error {
	return GracefulRestartApp(spec.ProcessNames, "")
}

// GracefulRestartApp 优雅关闭匹配进程并在需要时重新启动
func GracefulRestartApp(processNames []string, launchPath string) error {
	pids := DetectRunningProcesses(processNames)
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	if len(pids) > 0 {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(DetectRunningProcesses(processNames)) == 0 {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		for _, pid := range DetectRunningProcesses(processNames) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	launch := strings.TrimSpace(launchPath)
	if launch == "" {
		return nil
	}
	cmd := exec.Command(launch)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("重新启动应用失败 %s: %w", launch, err)
	}
	return nil
}
