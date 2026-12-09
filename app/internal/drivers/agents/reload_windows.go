//go:build windows

package registry

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

const wmClose = 0x0010

var (
	user32DLL                    = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32DLL.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32DLL.NewProc("GetWindowThreadProcessId")
	procPostMessageW             = user32DLL.NewProc("PostMessageW")

	enumCloseMu   sync.Mutex
	enumClosePIDs map[uint32]bool
	enumCloseOnce sync.Once
	enumCloseCB   uintptr
)

func cleanExplorerPath(path string) string {
	trimmed := strings.TrimSpace(path)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = trimmed[1 : len(trimmed)-1]
	}
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

func buildOpenInExplorerCmdLine(path string) (string, error) {
	clean := cleanExplorerPath(path)
	if clean == "" {
		return "", fmt.Errorf("目标路径不能为空")
	}
	info, err := os.Stat(clean)
	if err == nil {
		if info.IsDir() {
			return fmt.Sprintf(`explorer.exe "%s"`, clean), nil
		}
		return fmt.Sprintf(`explorer.exe /select,"%s"`, clean), nil
	}
	parent := findExistingAncestor(clean)
	if parent == "" {
		return "", fmt.Errorf("无法定位有效目录: %s", clean)
	}
	return fmt.Sprintf(`explorer.exe "%s"`, parent), nil
}

// OpenInExplorer 在 Windows 资源管理器中打开目录或定位高亮指定文件（非阻塞）
func OpenInExplorer(path string) error {
	cmdLine, err := buildOpenInExplorerCmdLine(path)
	if err != nil {
		return err
	}

	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: cmdLine,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开资源管理器失败: %w", err)
	}
	return nil
}

// OpenURL 使用系统默认浏览器或微软商店打开 http/https/ms-windows-store 链接（支持含 & 多参数合法查询串，经 Win32 ShellExecuteW 直开）
func OpenURL(rawURL string) error {
	u, err := validateExternalURL(rawURL)
	if err != nil {
		return err
	}
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	urlPtr, err := windows.UTF16PtrFromString(u)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verbPtr, urlPtr, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("打开链接失败: %w", err)
	}
	return nil
}

// OpenTerminal 按环境（Windows 本机或 WSL）与终端配置非阻塞启动交互式终端
func OpenTerminal(workDir, command, terminalProfile string, env envscan.Environment) error {
	return OpenTerminalWithEnv(workDir, command, terminalProfile, env, nil)
}

// OpenTerminalWithEnv 按环境与终端配置非阻塞启动交互式终端，并支持覆盖子进程环境变量（如脱敏启动）
func OpenTerminalWithEnv(workDir, command, terminalProfile string, env envscan.Environment, processEnv []string) error {
	workDir = strings.TrimSpace(workDir)
	command = strings.TrimSpace(command)
	profile := strings.ToLower(strings.TrimSpace(terminalProfile))
	if profile == "" {
		profile = "auto"
	}

	isWSL := env.Kind == envscan.KindWSL || envscan.IsWSLPath(workDir)
	if isWSL {
		return openWSLTerminal(workDir, command, profile, env, processEnv)
	}
	return openWindowsTerminal(workDir, command, profile, env, processEnv)
}

// OpenInExternalWT 以增强参数联动启动外部 Windows Terminal（支持复用专属窗口、指定 Profile、分屏与 WSL 目录）
func OpenInExternalWT(opts ExternalWTOptions) error {
	wtPath, err := exec.LookPath("wt.exe")
	if err != nil {
		if len(opts.LaunchArgs) > 0 {
			cmd := exec.Command(opts.LaunchArgs[0], opts.LaunchArgs[1:]...)
			cmd.Dir = opts.LaunchDir
			if len(opts.ProcessEnv) > 0 {
				cmd.Env = opts.ProcessEnv
			}
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000010}
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() { _ = cmd.Wait() }()
			return nil
		}
		// 本机未安装 Windows Terminal 时优雅回退传统外部终端
		return OpenTerminalWithEnv(opts.WorkDir, opts.Command, "pwsh", opts.Env, opts.ProcessEnv)
	}

	args := make([]string, 0, 20)
	if opts.ReuseWindow {
		args = append(args, "-w", "agent_deck")
	}
	switch strings.ToLower(strings.TrimSpace(opts.SplitMode)) {
	case "horizontal":
		args = append(args, "split-pane", "-V")
	case "vertical":
		args = append(args, "split-pane", "-H")
	default:
		args = append(args, "new-tab")
	}
	if title := strings.TrimSpace(opts.Title); title != "" {
		args = append(args, "--title", title)
	}
	if prof := strings.TrimSpace(opts.WTProfile); prof != "" {
		args = append(args, "-p", prof)
	}
	if len(opts.LaunchArgs) > 0 {
		if opts.LaunchDir != "" {
			args = append(args, "-d", opts.LaunchDir)
		}
		args = append(args, "--")
		for _, a := range opts.LaunchArgs {
			args = append(args, escapeWTArg(a))
		}
		cmd := exec.Command(wtPath, args...)
		if len(opts.ProcessEnv) > 0 {
			cmd.Env = opts.ProcessEnv
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}

	workDir := strings.TrimSpace(opts.WorkDir)
	command := strings.TrimSpace(opts.Command)
	isWSL := opts.IsWSL || opts.Env.Kind == envscan.KindWSL || envscan.IsWSLPath(workDir) || strings.HasPrefix(workDir, "/")

	if isWSL {
		distro := strings.TrimSpace(opts.Distro)
		if distro == "" {
			distro = strings.TrimSpace(opts.Env.Distro)
		}
		unixDir := ""
		if d, u, ok := envscan.ToWSLUnixPath(workDir); ok {
			if distro == "" {
				distro = d
			}
			unixDir = u
		} else if strings.HasPrefix(workDir, "/") {
			unixDir = workDir
		} else if d, u, ok := envscan.ToWSLUnixPath(opts.Env.HomeDir); ok {
			if distro == "" {
				distro = d
			}
			unixDir = u
		}
		wslArgs := make([]string, 0, 12)
		if distro != "" {
			wslArgs = append(wslArgs, "-d", distro)
		}
		if wslUser := extractWSLUser(opts.Env); wslUser != "" {
			wslArgs = append(wslArgs, "-u", wslUser)
		}
		if unixDir != "" {
			wslArgs = append(wslArgs, "--cd", unixDir)
		}
		if command != "" {
			cleanCmd := strings.TrimRight(strings.TrimSpace(command), "; ")
			shellCmd := cleanCmd + "; " + wslInteractiveExecForCommand(cleanCmd)
			wslArgs = append(wslArgs, "--", "bash", "-lic", escapeWTArg(shellCmd))
		}
		args = append(args, "--", "wsl.exe")
		args = append(args, wslArgs...)
	} else {
		if workDir == "" {
			workDir = strings.TrimSpace(opts.Env.HomeDir)
		}
		if workDir != "" {
			args = append(args, "-d", filepath.Clean(workDir))
		}
		if command != "" {
			shell := preferredPowerShellPath()
			args = append(args, "--", shell, "-NoLogo", "-NoExit", "-Command", escapeWTArg(command))
		}
	}

	cmd := exec.Command(wtPath, args...)
	if len(opts.ProcessEnv) > 0 {
		cmd.Env = opts.ProcessEnv
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("联动启动 Windows Terminal 失败: %w", err)
	}
	return nil
}

func openWSLTerminal(workDir, command, profile string, env envscan.Environment, processEnv []string) error {
	distro := strings.TrimSpace(env.Distro)
	unixDir := ""
	if d, u, ok := envscan.ToWSLUnixPath(workDir); ok {
		if distro == "" {
			distro = d
		}
		unixDir = u
	} else if workDir != "" && strings.HasPrefix(workDir, "/") {
		unixDir = workDir
	} else if d, u, ok := envscan.ToWSLUnixPath(env.HomeDir); ok {
		if distro == "" {
			distro = d
		}
		unixDir = u
	}

	wslArgs := make([]string, 0, 12)
	if distro != "" {
		wslArgs = append(wslArgs, "-d", distro)
	}
	if wslUser := extractWSLUser(env); wslUser != "" {
		wslArgs = append(wslArgs, "-u", wslUser)
	}
	if unixDir != "" {
		wslArgs = append(wslArgs, "--cd", unixDir)
	}
	if command != "" {
		cleanCmd := strings.TrimRight(strings.TrimSpace(command), "; ")
		shellCmd := cleanCmd + "; " + wslInteractiveExecForCommand(cleanCmd)
		wslArgs = append(wslArgs, "--", "bash", "-lic", shellCmd)
	}

	if shouldUseWindowsTerminal(profile) {
		if wtPath, err := exec.LookPath("wt.exe"); err == nil {
			wtWSLArgs := make([]string, 0, len(wslArgs))
			for _, a := range wslArgs {
				wtWSLArgs = append(wtWSLArgs, escapeWTArg(a))
			}
			args := append([]string{"new-tab", "--", "wsl.exe"}, wtWSLArgs...)
			cmd := exec.Command(wtPath, args...)
			if len(processEnv) > 0 {
				cmd.Env = processEnv
			}
			if err := cmd.Start(); err != nil {
				return fmt.Errorf("启动 Windows Terminal (WSL) 失败: %w", err)
			}
			return nil
		}
	}

	cmd := exec.Command("wsl.exe", wslArgs...)
	if len(processEnv) > 0 {
		cmd.Env = processEnv
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_CONSOLE,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 WSL 终端失败: %w", err)
	}
	return nil
}

func extractWSLUser(env envscan.Environment) string {
	parts := strings.Split(strings.TrimSpace(env.ID), ":")
	if len(parts) >= 3 && strings.EqualFold(parts[0], "wsl") && parts[2] != "" {
		return parts[2]
	}
	if _, unixHome, ok := envscan.ToWSLUnixPath(env.HomeDir); ok {
		if unixHome == "/root" || strings.HasPrefix(unixHome, "/root/") {
			return "root"
		}
		if strings.HasPrefix(unixHome, "/home/") {
			rest := strings.TrimPrefix(unixHome, "/home/")
			if u, _, _ := strings.Cut(rest, "/"); u != "" {
				return u
			}
		}
	}
	return ""
}

func openWindowsTerminal(workDir, command, profile string, env envscan.Environment, processEnv []string) error {
	if workDir == "" {
		workDir = strings.TrimSpace(env.HomeDir)
	}
	if workDir != "" {
		workDir = filepath.Clean(workDir)
	}

	if shouldUseWindowsTerminal(profile) {
		if wtPath, err := exec.LookPath("wt.exe"); err == nil {
			args := []string{"new-tab"}
			if workDir != "" {
				args = append(args, "-d", workDir)
			}
			if command != "" {
				shell := preferredPowerShellPath()
				args = append(args, "--", shell, "-NoExit", "-Command", escapeWTArg(command))
			}
			cmd := exec.Command(wtPath, args...)
			if len(processEnv) > 0 {
				cmd.Env = processEnv
			}
			if err := cmd.Start(); err != nil {
				return fmt.Errorf("启动 Windows Terminal 失败: %w", err)
			}
			return nil
		}
	}

	if profile == "cmd" {
		var cmdLine string
		switch {
		case workDir != "" && command != "":
			cmdLine = fmt.Sprintf(`cmd.exe /K "cd /d "%s" && %s"`, workDir, command)
		case workDir != "":
			cmdLine = fmt.Sprintf(`cmd.exe /K "cd /d "%s""`, workDir)
		case command != "":
			cmdLine = fmt.Sprintf(`cmd.exe /K "%s"`, command)
		default:
			cmdLine = `cmd.exe /K`
		}
		cmd := exec.Command("cmd.exe")
		if len(processEnv) > 0 {
			cmd.Env = processEnv
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NEW_CONSOLE,
			CmdLine:       cmdLine,
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("启动命令提示符失败: %w", err)
		}
		return nil
	}

	shell := preferredPowerShellPath()
	var scriptParts []string
	if workDir != "" {
		scriptParts = append(scriptParts, fmt.Sprintf("Set-Location -LiteralPath '%s'", escapePowerShellSingleQuoted(workDir)))
	}
	if command != "" {
		scriptParts = append(scriptParts, command)
	}
	args := []string{"-NoExit"}
	if len(scriptParts) > 0 {
		args = append(args, "-Command", strings.Join(scriptParts, "; "))
	}
	cmd := exec.Command(shell, args...)
	if len(processEnv) > 0 {
		cmd.Env = processEnv
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_CONSOLE,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 PowerShell 终端失败: %w", err)
	}
	return nil
}

func shouldUseWindowsTerminal(profile string) bool {
	return profile == "auto" || profile == "wt" || profile == ""
}

// escapeWTArg escapes EVERY semicolon (';' -> '\;') for Windows Terminal (wt.exe).
// Microsoft's AppCommandlineArgs splits on (^;|[^\\];), and Commandline::AddArg unconditionally
// replaces each '\;' with ';'. Unconditionally replacing ';' -> '\;' transforms \^k; into \^(k+1);,
// which prevents splitting (k+1 >= 1) and round-trips through AddArg back to the exact original \^k;.
func escapeWTArg(arg string) string {
	if !strings.ContainsRune(arg, ';') {
		return arg
	}
	return strings.ReplaceAll(arg, ";", `\;`)
}

func wslInteractiveExecForCommand(command string) string {
	if strings.Contains(command, "AGENT_DECK_SANITIZED_ENV") {
		return `unset BASH_ENV ENV ZDOTDIR; _ad_sh="${SHELL:-${BASH:-/bin/bash}}"; case "$_ad_sh" in *[bB][aA][sS][hH]|*[bB][aA][sS][hH].[eE][xX][eE]) exec "$_ad_sh" --norc -i ;; *[zZ][sS][hH]|*[zZ][sS][hH].[eE][xX][eE]) exec "$_ad_sh" -f -i ;; *) exec "${BASH:-/bin/bash}" --norc -i ;; esac`
	}
	return `exec "${SHELL:-/bin/bash}" -i`
}

func preferredPowerShellPath() string {
	if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
		return pwsh
	}
	return "powershell.exe"
}

// DetectRunningProcesses 通过 Win32 CreateToolhelp32Snapshot 纯 Go 枚举匹配进程 PID（零子进程开销）
func DetectRunningProcesses(names []string) []int {
	if len(names) == 0 {
		return nil
	}
	byName := snapshotRunningProcesses()
	return matchRunningPIDs(byName, names)
}

// snapshotRunningProcesses 单次系统调用构建当前所有进程名到 PID 列表的映射
func snapshotRunningProcesses() map[string][]int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}

	result := make(map[string][]int, 128)
	for {
		exeName := strings.ToLower(strings.TrimSpace(windows.UTF16ToString(entry.ExeFile[:])))
		if exeName != "" {
			pid := int(entry.ProcessID)
			result[exeName] = append(result[exeName], pid)
			if trimmed := strings.TrimSuffix(exeName, ".exe"); trimmed != exeName {
				result[trimmed] = append(result[trimmed], pid)
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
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

func queryWinProcessExePath(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// isWindowsGUIExecutable 通过极简 ~160B PE 头 Subsystem 读取与 (path, mtime, size) 缓存精确区分桌面 GUI 应用（2）与控制台 CLI（3），
// 彻底杜绝 Claude.exe (Desktop) 与 claude.exe (CLI) 大小写碰撞误杀。
func isWindowsGUIExecutable(exePath string) (isGUI bool, known bool) {
	return isPEWindowsGUIExecutableCached(exePath)
}

func isLikelyDesktopPath(exePath string) bool {
	if isCLIInstallPath(exePath) {
		return false
	}
	if gui, ok := isWindowsGUIExecutable(exePath); ok {
		return gui
	}
	low := strings.ToLower(strings.ReplaceAll(exePath, `\`, "/"))
	return strings.Contains(low, "anthropicclaude") || strings.Contains(low, "windowsapps") || strings.Contains(low, "/programs/")
}

func isConfirmedDesktopPath(exePath string) bool {
	gui, known := isWindowsGUIExecutable(exePath)
	return isConfirmedDesktopProcess(ProcessRecord{ExePath: exePath, GUIKnown: known, IsGUI: gui})
}

// matchRunningPIDsForSpec 按 Agent 类别精确过滤匹配进程（区分桌面 GUI 与 CLI 同名进程，并兼容 Cursor CLI 的内嵌 node.exe 运行态）
func matchRunningPIDsForSpec(byName map[string][]int, spec AgentSpec) []int {
	id := strings.ToLower(strings.TrimSpace(spec.ID))
	raw := matchRunningPIDs(byName, spec.ProcessNames)
	seen := make(map[int]bool, len(raw))
	needDesktop := isDesktopOrIDECategory(spec.Category)
	needCLI := strings.EqualFold(spec.Category, "CLI")
	strictUnknown := isSharedExeNameAgent(id)
	filtered := make([]int, 0, len(raw))
	addPID := func(pid int) {
		if !seen[pid] {
			seen[pid] = true
			filtered = append(filtered, pid)
		}
	}
	for _, pid := range raw {
		if !needDesktop && !needCLI {
			addPID(pid)
			continue
		}
		exePath := queryWinProcessExePath(pid)
		if exePath == "" {
			if !strictUnknown {
				addPID(pid)
			}
			continue
		}
		isDesktop := isLikelyDesktopPath(exePath)
		if needDesktop && strictUnknown {
			isDesktop = isConfirmedDesktopPath(exePath)
		}
		if needDesktop && isDesktop {
			addPID(pid)
		} else if needCLI && !isDesktop {
			addPID(pid)
		}
	}
	if id == "cursor_cli" {
		// Windows 上 cursor-agent / agent 启动脚本实际执行 %LOCALAPPDATA%\cursor-agent\versions\<ver>\node.exe index.js
		for _, pid := range matchRunningPIDs(byName, []string{"node.exe"}) {
			if seen[pid] {
				continue
			}
			if exePath := queryWinProcessExePath(pid); isCursorCLIExePath(exePath) {
				addPID(pid)
			}
		}
	}
	if len(filtered) > 1 {
		sort.Ints(filtered)
	}
	return filtered
}

// GracefulRestartAgent 仅针对指定 Agent 精确匹配桌面进程，关闭前自动记录可执行路径并在退出后重新拉起
func GracefulRestartAgent(spec AgentSpec) error {
	detect := func() []int {
		return matchRunningPIDsForSpec(snapshotRunningProcesses(), spec)
	}
	pids := detect()
	var launchPath string
	for _, pid := range pids {
		if exe := queryWinProcessExePath(pid); exe != "" {
			launchPath = exe
			break
		}
	}
	if launchPath == "" {
		if exe, _ := probeDesktopAppExe(spec.ID, nil, snapshotInstalledDesktopApps()); exe != "" {
			launchPath = exe
		}
	}
	return gracefulRestartPIDs(detect, launchPath)
}

// GracefulRestartApp 优雅关闭匹配桌面端进程并在需要时重新拉起（仅用于用户显式确认）
func GracefulRestartApp(processNames []string, launchPath string) error {
	// 对桌面端与 CLI 共用同名可执行文件的应用，自动过滤控制台 CLI 进程，防止重启桌面端误杀交互式 CLI
	filterDesktopGUI := false
	for _, n := range processNames {
		if isSharedExeNameAgent(strings.TrimSuffix(normalizeProcessName(n), ".exe")) {
			filterDesktopGUI = true
			break
		}
	}
	detect := func() []int {
		raw := DetectRunningProcesses(processNames)
		if !filterDesktopGUI {
			return raw
		}
		out := make([]int, 0, len(raw))
		for _, pid := range raw {
			if exe := queryWinProcessExePath(pid); isConfirmedDesktopPath(exe) {
				out = append(out, pid)
			}
		}
		return out
	}
	launch := strings.TrimSpace(launchPath)
	if launch == "" {
		for _, pid := range detect() {
			if exe := queryWinProcessExePath(pid); exe != "" {
				launch = exe
				break
			}
		}
	}
	return gracefulRestartPIDs(detect, launch)
}

func gracefulRestartPIDs(detect func() []int, launchPath string) error {
	pids := detect()
	if len(pids) > 0 {
		// 先向目标进程的顶层窗口发送 WM_CLOSE 请求优雅退出
		sendCloseToPIDs(pids)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(detect()) == 0 {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}

		// 若超时仍有残留，仅对精确匹配到的 PID 执行 TerminateProcess
		remaining := detect()
		for _, pid := range remaining {
			h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
			if err != nil {
				continue
			}
			_ = windows.TerminateProcess(h, 0)
			_ = windows.CloseHandle(h)
		}

		waitEnd := time.Now().Add(2 * time.Second)
		for time.Now().Before(waitEnd) {
			if len(detect()) == 0 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		// Electron / MSIX 应用释放单实例互斥锁与本地套接字需要短暂缓冲
		time.Sleep(600 * time.Millisecond)
	}

	launch := strings.TrimSpace(launchPath)
	if launch == "" {
		return nil
	}
	if err := LaunchDesktopApp(launch, ""); err != nil {
		return fmt.Errorf("重新启动应用失败 %s: %w", launch, err)
	}
	return nil
}

func sendCloseToPIDs(pids []int) {
	enumCloseOnce.Do(func() {
		enumCloseCB = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			var procID uint32
			_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&procID)))
			if enumClosePIDs[procID] {
				_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
			return 1
		})
	})

	enumCloseMu.Lock()
	defer enumCloseMu.Unlock()
	enumClosePIDs = make(map[uint32]bool, len(pids))
	for _, pid := range pids {
		enumClosePIDs[uint32(pid)] = true
	}
	_, _, _ = procEnumWindows.Call(enumCloseCB, 0)
	enumClosePIDs = nil
}

func findExistingAncestor(p string) string {
	cur := p
	for {
		parent := filepath.Dir(cur)
		if info, err := os.Stat(parent); err == nil && info.IsDir() {
			return parent
		}
		if parent == cur || parent == "." || parent == "" {
			return ""
		}
		cur = parent
	}
}
