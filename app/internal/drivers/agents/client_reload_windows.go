//go:build windows

package registry

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

const (
	winStillActive         uint32 = 259
	winProcessBasicInfo    uint32 = 0
	winPEBProcParamsOff64         = 0x20
	winProcParamsCmdLine64        = 0x70
	winMaxCmdLineBytes            = 8192
)

var (
	kernel32ReloadDLL      = windows.NewLazySystemDLL("kernel32.dll")
	procGetPkgFamilyName   = kernel32ReloadDLL.NewProc("GetPackageFamilyName")
	ntdllReloadDLL         = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInfoProcess = ntdllReloadDLL.NewProc("NtQueryInformationProcess")
)

type winProcessBasicInfo64 struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessId              uintptr
	InheritedFromUniqueProcessId uintptr
}

type winUnicodeString64 struct {
	Length        uint16
	MaximumLength uint16
	_             uint32
	Buffer        uintptr
}

var relevantReloadProcessNames = map[string]bool{
	"chatgpt.exe":              true,
	"codex.exe":                true,
	"codex-code-mode-host.exe": true,
	"codex-command-runner.exe": true,
	"claude.exe":               true,
	"code.exe":                 true,
	"code - insiders.exe":      true,
	"cursor.exe":               true,
	"cursor-agent.exe":         true,
	"windsurf.exe":             true,
	"kiro.exe":                 true,
	"kiro-cli.exe":             true,
	"antigravity.exe":          true,
	"agy.exe":                  true,
	"opencode.exe":             true,
	"goose.exe":                true,
	"zcode.exe":                true,
	"openclaw.exe":             true,
	"dsh.exe":                  true,
	"workbuddy.exe":            true,
	"codebuddy.exe":            true,
	"zed.exe":                  true,
	"gemini.exe":               true,
	"grok.exe":                 true,
	"copilot.exe":              true,
	"hermes.exe":               true,
	"pi.exe":                   true,
	"omp.exe":                  true,
	"kimi.exe":                 true,
	"mcode.exe":                true,
	"aider.exe":                true,
	"cline.exe":                true,
	"q.exe":                    true,
}

var cmdLineInspectNames = map[string]bool{
	"codex.exe":           true,
	"claude.exe":          true,
	"openclaw.exe":        true,
	"dsh.exe":             true,
	"code.exe":            true,
	"code - insiders.exe": true,
	"cursor.exe":          true,
	"windsurf.exe":        true,
	"kiro.exe":            true,
	"antigravity.exe":     true,
}

func defaultClientReloadEnv() ClientReloadEnv {
	return ClientReloadEnv{
		ListProcesses:      listRelevantProcessesWindows,
		ReadCodexDaemon:    readCodexDaemonWindows,
		DetectIDEExtension: detectInstalledIDEExtensionWindows,
		FindAppAlias:       findWindowsAppAlias,
		Now:                time.Now,
	}
}

// listRelevantProcessesWindows 单次 Toolhelp32 快照枚举本机与 AI Agent/IDE 相关的运行中进程（零子进程，毫秒级）。
// 同时保留父进程链上的中间节点（如 node.exe / cmd.exe）以准确将插件子进程归属至宿主 IDE。
func listRelevantProcessesWindows(env envscan.Environment) ([]ProcessRecord, error) {
	if env.Kind == envscan.KindWSL {
		return listWSLReloadProcesses(env)
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, err
	}

	type rawEntry struct {
		pid  int
		ppid int
		name string
	}
	all := make([]rawEntry, 0, 256)
	byPID := make(map[int]rawEntry, 256)
	for {
		name := normalizeProcessName(windows.UTF16ToString(entry.ExeFile[:]))
		if name != "" && entry.ProcessID > 0 {
			re := rawEntry{
				pid:  int(entry.ProcessID),
				ppid: int(entry.ParentProcessID),
				name: name,
			}
			all = append(all, re)
			byPID[re.pid] = re
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}

	// 收集候选目标及其祖先链上的 PID（便于从 extensionHost / node.exe 向上溯源到 Code.exe / Cursor.exe）
	includePID := make(map[int]bool, 64)
	cursorCLINodePIDs := make(map[int]bool)
	for _, re := range all {
		matched := relevantReloadProcessNames[re.name]
		if !matched && re.name == "node.exe" {
			if exe := queryWinProcessExePath(re.pid); isCursorCLIExePath(exe) {
				matched = true
				cursorCLINodePIDs[re.pid] = true
			}
		}
		if !matched {
			continue
		}
		includePID[re.pid] = true
		cur := re.ppid
		for depth := 0; depth < 8 && cur > 0; depth++ {
			if includePID[cur] {
				break
			}
			parent, ok := byPID[cur]
			if !ok || parent.pid == parent.ppid {
				break
			}
			includePID[parent.pid] = true
			cur = parent.ppid
		}
	}

	guiCache := make(map[string]struct {
		isGUI bool
		known bool
	}, 16)
	selfPID := os.Getpid()

	out := make([]ProcessRecord, 0, len(includePID))
	for _, re := range all {
		if !includePID[re.pid] || re.pid == selfPID {
			continue
		}
		rec := ProcessRecord{
			PID:       re.pid,
			ParentPID: re.ppid,
			Name:      re.name,
		}
		rec.ExePath, rec.StartedAt, rec.CreationFiletime, rec.PackageFamilyName = queryWinProcessIdentity(re.pid)
		if relevantReloadProcessNames[re.name] || cursorCLINodePIDs[re.pid] {
			if rec.ExePath != "" {
				key := strings.ToLower(rec.ExePath)
				if cached, ok := guiCache[key]; ok {
					rec.IsGUI = cached.isGUI
					rec.GUIKnown = cached.known
				} else {
					isGUI, known := isWindowsGUIExecutable(rec.ExePath)
					guiCache[key] = struct {
						isGUI bool
						known bool
					}{isGUI: isGUI, known: known}
					rec.IsGUI = isGUI
					rec.GUIKnown = known
				}
			}
			if cmdLineInspectNames[re.name] {
				var transportKnown bool
				rec.CmdLine, rec.StdoutPipe, transportKnown = queryWinProcessCmdLine(re.pid)
				rec.InspectionUnknown = rec.CmdLine == "" || !transportKnown
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

func queryWinProcessIdentity(pid int) (exePath string, startedAt time.Time, creationFT uint64, pfn string) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", time.Time{}, 0, ""
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err == nil && size > 0 {
		exePath = windows.UTF16ToString(buf[:size])
	}

	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err == nil {
		creationFT = filetimeToUint64(created)
		startedAt = parseWindowsFiletimeToTime(creationFT)
	}

	pfn = queryWinProcessPackageFamilyName(h)
	if pfn == "" && exePath != "" {
		pfn = extractPackageFamilyNameFromWindowsAppsPath(exePath)
	}
	return exePath, startedAt, creationFT, pfn
}

func queryWinProcessPackageFamilyName(h windows.Handle) string {
	if procGetPkgFamilyName.Find() != nil {
		return ""
	}
	var length uint32 = 128
	buf := make([]uint16, length)
	r1, _, _ := procGetPkgFamilyName.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&length)),
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if r1 == 0 && length > 0 {
		return strings.TrimSpace(windows.UTF16ToString(buf[:length]))
	}
	// ERROR_INSUFFICIENT_BUFFER (122)
	if r1 == 122 && length > 0 && length <= 512 {
		buf = make([]uint16, length)
		r1, _, _ = procGetPkgFamilyName.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&length)),
			uintptr(unsafe.Pointer(&buf[0])),
		)
		if r1 == 0 && length > 0 {
			return strings.TrimSpace(windows.UTF16ToString(buf[:length]))
		}
	}
	return ""
}

func queryWinProcessCmdLine(pid int) (string, bool, bool) {
	if runtime.GOARCH != "amd64" || procNtQueryInfoProcess.Find() != nil {
		return "", false, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ|windows.PROCESS_DUP_HANDLE, false, uint32(pid))
	if err != nil {
		return "", false, false
	}
	defer windows.CloseHandle(h)

	var pbi winProcessBasicInfo64
	var retLen uint32
	status, _, _ := procNtQueryInfoProcess.Call(
		uintptr(h),
		uintptr(winProcessBasicInfo),
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if status != 0 || pbi.PebBaseAddress == 0 {
		return "", false, false
	}

	var procParams uintptr
	var readBytes uintptr
	if err := windows.ReadProcessMemory(
		h,
		pbi.PebBaseAddress+winPEBProcParamsOff64,
		(*byte)(unsafe.Pointer(&procParams)),
		unsafe.Sizeof(procParams),
		&readBytes,
	); err != nil || procParams == 0 {
		return "", false, false
	}

	var cmdUS winUnicodeString64
	if err := windows.ReadProcessMemory(
		h,
		procParams+winProcParamsCmdLine64,
		(*byte)(unsafe.Pointer(&cmdUS)),
		unsafe.Sizeof(cmdUS),
		&readBytes,
	); err != nil || cmdUS.Length == 0 || cmdUS.Buffer == 0 {
		return "", false, false
	}

	byteLen := int(cmdUS.Length)
	if byteLen > winMaxCmdLineBytes {
		return "", false, false
	}
	if byteLen%2 != 0 {
		byteLen--
	}
	if byteLen <= 0 {
		return "", false, false
	}
	raw := make([]byte, byteLen)
	if err := windows.ReadProcessMemory(h, cmdUS.Buffer, &raw[0], uintptr(byteLen), &readBytes); err != nil || readBytes < 2 {
		return "", false, false
	}
	n := int(readBytes) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = uint16(raw[i*2]) | uint16(raw[i*2+1])<<8
	}
	stdoutPipe, stdoutKnown := false, false
	var remoteStdout uintptr
	if err := windows.ReadProcessMemory(h, procParams+0x28, (*byte)(unsafe.Pointer(&remoteStdout)), unsafe.Sizeof(remoteStdout), &readBytes); err == nil && remoteStdout != 0 {
		var duplicate windows.Handle
		if err := windows.DuplicateHandle(h, windows.Handle(remoteStdout), windows.CurrentProcess(), &duplicate, 0, false, windows.DUPLICATE_SAME_ACCESS); err == nil {
			kind, typeErr := windows.GetFileType(duplicate)
			stdoutKnown = typeErr == nil && (kind == windows.FILE_TYPE_PIPE || kind == windows.FILE_TYPE_CHAR || kind == windows.FILE_TYPE_DISK)
			stdoutPipe = stdoutKnown && kind == windows.FILE_TYPE_PIPE
			_ = windows.CloseHandle(duplicate)
		}
	}
	return strings.TrimSpace(windows.UTF16ToString(u16)), stdoutPipe, stdoutKnown
}

func parseReloadCommandLine(command string) []string {
	args, err := windows.DecomposeCommandLine(command)
	if err != nil {
		return nil
	}
	return args
}

func queryWinProcessFiletimeAndAlive(pid int) (filetime uint64, alive bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil || exitCode != winStillActive {
		return 0, false
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, true
	}
	return filetimeToUint64(created), true
}

func filetimeToUint64(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

func readCodexDaemonWindows(env envscan.Environment, processes []ProcessRecord) (*DaemonPIDRecord, error) {
	codexHome := resolveCodexHomeDir(env)
	if codexHome == "" {
		return nil, fmt.Errorf("missing target Codex home")
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "app-server-daemon", "daemon.pid"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read Codex daemon identity: %w", err)
	}
	record, err := parseCodexDaemonPIDFile(raw)
	if err != nil {
		return nil, err
	}
	if env.Kind == envscan.KindWSL {
		for _, process := range processes {
			if process.PID != record.PID || !process.IsWSL {
				continue
			}
			matches, err := matchLinuxCodexDaemon(record, process)
			if err != nil || !matches {
				return nil, err
			}
			return &DaemonPIDRecord{PID: record.PID, StartedAt: process.StartedAt, Alive: true, IsWSL: true,
				HomeDir: codexHome, BootID: process.BootID, StartTicks: process.StartTicks, StartText: process.StartText}, nil
		}
		return nil, nil
	}
	expectedFT, err := strconv.ParseUint(strings.TrimSpace(record.ProcessStartTime), 10, 64)
	if err != nil || expectedFT == 0 {
		return nil, fmt.Errorf("invalid Codex daemon creation time")
	}
	client := AffectedRunningClient{DisplayName: "Codex Managed Daemon", PIDs: []int{record.PID}, DaemonFiletime: expectedFT}
	verified, err := openVerifiedReloadProcesses(client, false)
	if err != nil {
		return nil, err
	}
	defer closeReloadProcesses(verified)
	if len(verified) == 0 {
		return nil, nil
	}
	return &DaemonPIDRecord{PID: record.PID, StartedAt: parseWindowsFiletimeToTime(expectedFT), RawFiletime: expectedFT,
		Alive: true, HomeDir: codexHome}, nil
}

func resolveCodexHomeDir(env envscan.Environment) string {
	if env.Kind == envscan.KindWSL {
		// WSL 环境信息不完整（缺少 HomeDir）时严禁回退读取 Windows 用户目录
		if strings.TrimSpace(env.HomeDir) == "" {
			return ""
		}
		return env.JoinHome(".codex")
	}
	if custom := strings.TrimSpace(os.Getenv("CODEX_HOME")); custom != "" {
		return filepath.Clean(custom)
	}
	if strings.TrimSpace(env.HomeDir) != "" {
		return env.JoinHome(".codex")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

func detectInstalledIDEExtensionWindows(env envscan.Environment, ideID, extPrefix string) bool {
	home := env.HomeDir
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil || home == "" {
			return false
		}
	}
	rel := ""
	for _, h := range knownIDEHosts {
		if h.ID == ideID {
			rel = h.ExtDirRel
			break
		}
	}
	if rel == "" {
		return false
	}
	if env.Kind == envscan.KindWSL {
		if ideID == "vscode_insiders" {
			rel = ".vscode-server-insiders/extensions"
		} else {
			rel = strings.TrimSuffix(rel, "/extensions") + "-server/extensions"
		}
	}
	extDir := filepath.Join(home, filepath.FromSlash(rel))
	entries, err := os.ReadDir(extDir)
	if err != nil {
		return false
	}
	lowPref := strings.ToLower(strings.TrimSpace(extPrefix))
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), lowPref) {
			return true
		}
	}
	return false
}

func findWindowsAppAlias(aliasName string) string {
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localApp == "" || strings.TrimSpace(aliasName) == "" {
		return ""
	}
	cand := filepath.Join(localApp, "Microsoft", "WindowsApps", aliasName)
	if isRegularOrAppExecAlias(cand) {
		return cand
	}
	return ""
}

func executeClientReloadActionOS(client AffectedRunningClient, mode ClientActionMode, env envscan.Environment) ClientReloadActionResult {
	switch mode {
	case ActionRestartDaemon:
		return restartCodexDaemonWindows(client, env)
	case ActionKillWorker:
		return killVerifiedPIDsWindows(client, false)
	case ActionKillOnly:
		return killVerifiedPIDsWindows(client, true)
	case ActionRestartApp:
		return restartVerifiedClientAppWindows(client)
	default:
		return ClientReloadActionResult{
			Success: false,
			Error:   "unsupported reload action mode",
		}
	}
}

func restartCodexDaemonWindows(client AffectedRunningClient, env envscan.Environment) ClientReloadActionResult {
	// 优先调用官方 `codex app-server daemon restart`（优雅等待在途任务收尾并拉起新守护进程，不绑定 KILL_ON_JOB_CLOSE）
	if client.IsWSLDaemon && env.Kind == envscan.KindWSL {
		distro := strings.TrimSpace(env.Distro)
		if distro == "" {
			return ClientReloadActionResult{
				Success: false,
				Error:   "missing target WSL distro name; refusing to target default WSL distribution",
			}
		}
		if len(client.PIDs) != 1 || client.DaemonBootID == "" || client.DaemonStartTicks == 0 {
			return ClientReloadActionResult{Error: "cannot verify the original WSL daemon identity; re-check processes"}
		}
		processes, err := listWSLReloadProcesses(env)
		if err != nil {
			return ClientReloadActionResult{Error: err.Error()}
		}
		current, err := readCodexDaemonWindows(env, processes)
		if err != nil {
			return ClientReloadActionResult{Error: err.Error()}
		}
		if current == nil || current.PID != client.PIDs[0] || current.BootID != client.DaemonBootID || current.StartTicks != client.DaemonStartTicks {
			return reloadClientNotRunning(client)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		args := make([]string, 0, 10)
		args = append(args, "-d", distro)
		if wslUser := extractWSLUser(env); wslUser != "" {
			args = append(args, "-u", wslUser)
		}
		args = append(args, "--", "bash", "-lc", "codex app-server daemon restart")
		cmd := exec.CommandContext(ctx, "wsl.exe", args...)
		cmd.Stdin = nil
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = strings.TrimSpace(stdout.String())
			}
			if detail == "" {
				detail = err.Error()
			}
			return ClientReloadActionResult{
				Success: false,
				Error:   detail,
			}
		}
		return ClientReloadActionResult{
			Success: true,
			Message: i18n.T("t_client_reload_result_daemon_restarted"),
		}
	}

	// Windows 本机守护进程：先确认其仍在运行，避免 `daemon restart` 在空闲时额外拉起新常驻进程
	processes, verifyErr := openVerifiedReloadProcesses(client, false)
	if verifyErr != nil {
		return ClientReloadActionResult{Error: verifyErr.Error()}
	}
	defer closeReloadProcesses(processes)
	if len(processes) == 0 {
		return ClientReloadActionResult{
			Success:    true,
			NotRunning: true,
			Message:    i18n.Tf("t_client_reload_result_not_running", i18n.Args{"name": client.DisplayName}),
		}
	}

	spec, _ := FindSpec("codex")
	codexBin := probeHostWindowsCLI(spec, env)
	if codexBin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, codexBin, "app-server", "daemon", "restart")
		cmd.Stdin = nil
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return ClientReloadActionResult{Error: fmt.Sprintf("Codex daemon restart failed: %v", err)}
		}
		return ClientReloadActionResult{Success: true, Message: i18n.T("t_client_reload_result_daemon_restarted")}
	}
	return ClientReloadActionResult{Error: "Codex executable could not be found; daemon was not stopped"}
}

func restartVerifiedClientAppWindows(client AffectedRunningClient) ClientReloadActionResult {
	processes, err := openVerifiedReloadProcesses(client, true)
	if err != nil {
		return ClientReloadActionResult{Error: err.Error()}
	}
	defer closeReloadProcesses(processes)
	if len(processes) == 0 {
		return reloadClientNotRunning(client)
	}
	if err := stopReloadProcesses(client, processes, 4*time.Second); err != nil {
		return ClientReloadActionResult{Error: fmt.Sprintf("before relaunch: %v", err)}
	}
	time.Sleep(600 * time.Millisecond)

	// 按优先级重新拉起：AppExecutionAlias -> MSIX shell:AppsFolder -> 捕获到的原始 ExePath
	var launchErr error
	launched := false
	if alias := strings.TrimSpace(client.AppExecutionAlias); alias != "" {
		if err := LaunchDesktopApp(alias, ""); err == nil {
			launched = true
		} else {
			launchErr = err
		}
	}
	if !launched && strings.TrimSpace(client.PackageFamilyName) != "" {
		if err := LaunchDesktopApp(`shell:AppsFolder\`+strings.TrimSpace(client.PackageFamilyName)+"!App", ""); err == nil {
			launched = true
		} else {
			launchErr = err
		}
	}
	if !launched && strings.TrimSpace(client.LaunchPath) != "" {
		if err := LaunchDesktopApp(client.LaunchPath, ""); err == nil {
			launched = true
		} else {
			launchErr = err
		}
	}

	if !launched {
		if launchErr != nil {
			return ClientReloadActionResult{
				Success: false,
				Error:   fmt.Sprintf("%v", launchErr),
			}
		}
		return ClientReloadActionResult{
			Success: true,
			Message: i18n.Tf("t_client_reload_result_relaunch_missing", i18n.Args{"name": client.DisplayName}),
		}
	}

	return ClientReloadActionResult{
		Success: true,
		Message: i18n.Tf("t_client_reload_result_restarted", i18n.Args{"name": client.DisplayName}),
	}
}
