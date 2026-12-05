//go:build windows

package registry

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// findVSCodeCandidates 按优先级枚举本机可能的 VS Code 入口路径（去重）
func findVSCodeCandidates() []string {
	var out []string
	seen := make(map[string]bool, 8)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] {
			return
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			seen[key] = true
			out = append(out, p)
		}
	}
	for _, name := range []string{"code.cmd", "code.exe", "Code.exe", "code"} {
		if p, err := exec.LookPath(name); err == nil {
			add(p)
		}
	}
	for _, c := range []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Microsoft VS Code", "bin", "code.cmd"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft VS Code", "bin", "code.cmd"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Microsoft VS Code", "Code.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft VS Code", "Code.exe"),
	} {
		add(c)
	}
	return out
}

// FindVSCodeCLI 探测本机 VS Code 命令行入口（优先直接可执行文件与官方 code.cmd 定位真实 Code.exe）
func FindVSCodeCLI() string {
	candidates := findVSCodeCandidates()
	for _, c := range candidates {
		if _, _, _, err := ResolveVSCodeLaunch(c, nil); err == nil {
			return c
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

// ResolveVSCodeLaunch 将探测到的 VS Code 入口解析为直接 CreateProcess 可执行文件与参数，
// 严禁经由 cmd.exe /C 执行批处理包装器，彻底杜绝 & | > < % ^ 等 CMD 元字符命令注入。
func ResolveVSCodeLaunch(codeBin string, args []string) (exePath string, launchArgs []string, extraEnv []string, err error) {
	bin := strings.TrimSpace(codeBin)
	if bin == "" {
		return "", nil, nil, fmt.Errorf("未检测到本机 VS Code（未找到 Code.exe）")
	}
	ext := strings.ToLower(filepath.Ext(bin))
	if ext == ".exe" {
		return bin, append([]string(nil), args...), nil, nil
	}

	// 若命中 bin\code.cmd 等包装脚本，解析出底层 Code.exe + out\cli.js 直接启动，零 cmd.exe 介入
	if ext == ".cmd" || ext == ".bat" {
		if info, serr := os.Stat(bin); serr == nil && !info.IsDir() && info.Size() <= 64*1024 {
			if raw, rerr := os.ReadFile(bin); rerr == nil {
				if parsedExe, parsedJS, ok := ParseVSCodeCmdWrapper(bin, raw); ok {
					if eInfo, eErr := os.Stat(parsedExe); eErr == nil && !eInfo.IsDir() {
						if jInfo, jErr := os.Stat(parsedJS); jErr == nil && !jInfo.IsDir() {
							fullArgs := append([]string{parsedJS}, args...)
							return parsedExe, fullArgs, []string{"VSCODE_DEV=", "ELECTRON_RUN_AS_NODE=1"}, nil
						}
					}
				}
			}
		}
	}

	// 仅在同一安装包的上级目录尝试定位同源的 Code.exe / Code - Insiders.exe / VSCodium.exe
	parentDir := filepath.Dir(filepath.Dir(bin))
	for _, exeName := range []string{"Code.exe", "Code - Insiders.exe", "VSCodium.exe"} {
		cand := filepath.Join(parentDir, exeName)
		if info, serr := os.Stat(cand); serr == nil && !info.IsDir() {
			return cand, append([]string(nil), args...), nil, nil
		}
	}

	return "", nil, nil, fmt.Errorf("无法定位安全的 VS Code 可执行文件（已拒绝经由 cmd.exe 执行 %s）", filepath.Base(bin))
}

// OpenInVSCode 直接通过 Code.exe 启动 VS Code 打开目录或跳转精确行号（零 cmd.exe 注入，完整保留 WSL Remote 上下文）
func OpenInVSCode(opts VSCodeOpenOptions) error {
	args, err := BuildVSCodeArgs(opts)
	if err != nil {
		return err
	}
	candidates := findVSCodeCandidates()
	if len(candidates) == 0 {
		return fmt.Errorf("未检测到本机 VS Code（未找到 code 命令）")
	}
	var (
		exePath    string
		launchArgs []string
		extraEnv   []string
		lastErr    error
	)
	for _, c := range candidates {
		exePath, launchArgs, extraEnv, lastErr = ResolveVSCodeLaunch(c, args)
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return lastErr
	}

	cmd := exec.Command(exePath, launchArgs...)
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnvOverrides(os.Environ(), extraEnv)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 VS Code 失败: %w", err)
	}
	return nil
}

func mergeEnvOverrides(base, overrides []string) []string {
	overrideKeys := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overrideKeys[strings.ToUpper(k)] = true
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && overrideKeys[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, overrides...)
	return out
}
