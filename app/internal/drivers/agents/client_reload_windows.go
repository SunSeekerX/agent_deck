//go:build windows

package registry

import (
	"bytes"
	"context"
	"errors"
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
	"antigravity ide.exe":      true,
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
	"antigravity ide.exe": true,
}

func defaultClientReloadEnv() ClientReloadEnv {
	return ClientReloadEnv{
		ListProcesses:      listRelevantProcessesWindows,
		ReadCodexDaemon:    detectCodexDaemonWindows,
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

var (
	codexDaemonRestartTotalBudget = 30 * time.Second
	codexDaemonVerifyWindow       = 3 * time.Second
	codexDaemonVerifyInterval     = 150 * time.Millisecond
)

var cancelReloadIO = kernel32ReloadDLL.NewProc("CancelSynchronousIo")

// 9P 或网络盘的同步读取必须取消对应线程上的 I/O，退出后才能复用该线程。
func readFileWithContext(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ctx.Done() == nil {
		return os.ReadFile(path)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread, err := windows.OpenThread(windows.THREAD_TERMINATE, false, windows.GetCurrentThreadId())
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(thread)
	done := make(chan struct{})
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		for {
			cancelReloadIO.Call(uintptr(thread))
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
	data, err := os.ReadFile(path)
	close(done)
	if !stop() {
		<-stopped
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return data, err
}

// verifyWindowsCodexDaemonProcess 严格核验 Windows 本机目标 PID 确实是存活的 Codex Managed Daemon：
// 1. 句柄存活且 CreationFiletime 与 expectedFT 精确一致；
// 2. 通过句柄实时查询绝对镜像路径并确认属于 Codex 二进制；
// 3. 核验命令行包含 `app-server --managed-daemon`，防止 daemon.pid 指向无关进程被误执行。
func verifyWindowsCodexDaemonProcess(pid int, expectedFT uint64, processes []ProcessRecord) (string, bool, error) {
	if pid <= 0 || expectedFT == 0 {
		return "", false, fmt.Errorf("invalid Windows Codex daemon identity")
	}
	client := AffectedRunningClient{DisplayName: "Codex Managed Daemon", PIDs: []int{pid}, DaemonFiletime: expectedFT}
	verified, err := openVerifiedReloadProcesses(client, false)
	if err != nil {
		return "", false, err
	}
	defer closeReloadProcesses(verified)
	if len(verified) == 0 {
		return "", false, nil
	}
	h := verified[0].handle
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return "", false, fmt.Errorf("cannot inspect Windows Codex daemon PID %d executable", pid)
	}
	exePath := strings.TrimSpace(windows.UTF16ToString(buf[:size]))
	if !filepath.IsAbs(exePath) || !isCodexBinaryName(filepath.Base(exePath)) {
		return "", false, nil
	}

	cmdLine := ""
	for _, process := range processes {
		if process.PID == pid && !process.IsWSL && process.CreationFiletime == expectedFT && strings.TrimSpace(process.CmdLine) != "" {
			cmdLine = process.CmdLine
			break
		}
	}
	if cmdLine == "" {
		cmdLine, _, _ = queryWinProcessCmdLine(pid)
	}
	if exited, exErr := reloadProcessExited(verified[0]); exErr != nil {
		return "", false, exErr
	} else if exited {
		return "", false, nil
	}
	if strings.TrimSpace(cmdLine) == "" {
		return "", false, fmt.Errorf("cannot inspect Windows Codex daemon PID %d command line", pid)
	}
	args := parseReloadCommandLine(cmdLine)
	if codexReloadSubcommand(args) != "app-server" || !reloadHasArgument(args, "--managed-daemon") {
		return "", false, nil
	}
	return exePath, true, nil
}

func detectCodexDaemonWindows(req ClientReloadRequest, processes []ProcessRecord) (*DaemonPIDRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	home, err := codexReloadHome(ctx, req)
	if err != nil {
		return nil, err
	}
	return readCodexDaemonWindowsCtx(ctx, req.Env, home, processes)
}

func codexReloadHome(ctx context.Context, req ClientReloadRequest) (string, error) {
	env := req.Env
	if env.Kind != envscan.KindWSL {
		return resolveCodexHomeDir(env), nil
	}
	root := wslUNCRootFromHome(env.HomeDir)
	distro, _, ok := envscan.ToWSLUnixPath(env.HomeDir)
	if !ok || !strings.EqualFold(distro, env.Distro) || extractWSLUser(env) == "" {
		return "", fmt.Errorf("invalid WSL home or distribution")
	}
	if req.daemonHomeConflict {
		return "", errors.New(codexHomeConflictMessage)
	}
	target := req.daemonHomeDir
	for _, p := range req.WrittenPaths {
		if base := filepath.Base(p); base != "config.toml" && base != "auth.json" {
			continue
		}
		d, u, unc := envscan.ToWSLUnixPath(p)
		if unc {
			if !strings.EqualFold(d, env.Distro) {
				return "", fmt.Errorf("Codex configuration belongs to a different WSL distribution")
			}
		} else if strings.HasPrefix(p, "/") {
			u = p
		} else {
			return "", fmt.Errorf("cannot determine WSL Codex configuration directory")
		}
		dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(u)))
		if target != "" && target != dir {
			return "", errors.New(codexHomeConflictMessage)
		}
		target = dir
	}
	if target != "" {
		return target, nil
	}
	if len(req.WrittenPaths) > 0 {
		return "", fmt.Errorf("no unambiguous Codex config or auth path; check the target directory")
	}
	login := lookupWSLCodexEnv(ctx, env)
	if login == nil {
		return "", fmt.Errorf("cannot determine login CODEX_HOME; check WSL environment")
	}
	if custom := login["CODEX_HOME"]; custom != "" {
		if sanitizeWSLExecPath(custom) != custom || strings.Contains(custom, "\\") || filepath.Clean(filepath.FromSlash(custom)) == `\` {
			return "", fmt.Errorf("invalid WSL CODEX_HOME")
		}
		return filepath.Join(root, filepath.FromSlash(custom)), nil
	}
	return env.JoinHome(".codex"), nil
}

func readCodexDaemonWindowsCtx(ctx context.Context, env envscan.Environment, codexHome string, processes []ProcessRecord) (*DaemonPIDRecord, error) {
	if codexHome == "" {
		return nil, fmt.Errorf("missing target Codex home")
	}
	raw, err := readFileWithContext(ctx, filepath.Join(codexHome, "app-server-daemon", "daemon.pid"))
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
				HomeDir: codexHome, pidRecord: string(raw), ExePath: sanitizeWSLExecPath(process.ExePath), BootID: process.BootID, StartTicks: process.StartTicks, StartText: process.StartText}, nil
		}
		return nil, nil
	}
	expectedFT, err := strconv.ParseUint(strings.TrimSpace(record.ProcessStartTime), 10, 64)
	if err != nil || expectedFT == 0 {
		return nil, fmt.Errorf("invalid Codex daemon creation time")
	}
	exePath, ok, err := verifyWindowsCodexDaemonProcess(record.PID, expectedFT, processes)
	if err != nil || !ok {
		return nil, err
	}
	return &DaemonPIDRecord{PID: record.PID, StartedAt: parseWindowsFiletimeToTime(expectedFT), RawFiletime: expectedFT,
		Alive: true, HomeDir: codexHome, ExePath: exePath}, nil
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

func withEnvOverride(base []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, item := range base {
		if len(item) >= len(prefix) && strings.EqualFold(item[:len(prefix)], prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, item)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

func restartCodexDaemonWindows(client AffectedRunningClient, env envscan.Environment) ClientReloadActionResult {
	// 统一单调总超时覆盖环境采样、身份核验、重启执行与落盘验真全流程，杜绝 9P 挂死无超时。
	// 严守 DEC.md 约束：WSL 与 Windows 守护进程重启均不绑定 KILL_ON_JOB_CLOSE Job Object。
	ctx, cancel := context.WithTimeout(context.Background(), codexDaemonRestartTotalBudget)
	defer cancel()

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

		home := client.DaemonHomeDir
		if home == "" {
			return ClientReloadActionResult{Error: "missing selected Codex home; re-check processes"}
		}
		login := lookupWSLCodexEnv(ctx, env)
		if login == nil {
			return ClientReloadActionResult{Error: "cannot read fresh WSL login environment; restart manually"}
		}
		config, err := readFileWithContext(ctx, filepath.Join(home, "config.toml"))
		if err != nil && !os.IsNotExist(err) {
			return ClientReloadActionResult{Error: err.Error()}
		}
		vars, err := codexDaemonEnv(config, login)
		if err != nil {
			return ClientReloadActionResult{Error: err.Error()}
		}
		vars["PATH"] = login["PATH"]
		processes, err := listWSLReloadProcessesCtx(ctx, env)
		if err != nil {
			return ClientReloadActionResult{Error: err.Error()}
		}
		current, err := readCodexDaemonWindowsCtx(ctx, env, home, processes)
		if err != nil {
			return ClientReloadActionResult{Error: err.Error()}
		}
		if current == nil || current.PID != client.PIDs[0] || current.BootID != client.DaemonBootID || current.StartTicks != client.DaemonStartTicks {
			for _, p := range processes {
				if p.PID == client.PIDs[0] && p.BootID == client.DaemonBootID && p.StartTicks == client.DaemonStartTicks {
					return ClientReloadActionResult{Error: "cannot verify original Codex daemon; re-check processes"}
				}
			}
			return reloadClientNotRunning(client)
		}

		_, unixHome, _ := envscan.ToWSLUnixPath(env.HomeDir)
		script := buildWSLCodexDaemonRestartScript(wslCodexDaemonRestartOptions{
			EnvVars: vars, Home: unixHome, CodexHome: toWSLUnixCodexHome(env, current.HomeDir), Expected: *current,
		})
		deadline, _ := ctx.Deadline()
		remaining := time.Until(deadline) - 2*time.Second
		if remaining < time.Second {
			return ClientReloadActionResult{Error: "insufficient time to restart Codex safely"}
		}
		args := []string{"-d", distro, "-u", extractWSLUser(env), "--cd", "/", "-e", "/usr/bin/env", "-i", "PATH=/usr/bin:/bin", "/usr/bin/timeout", "-k", "1", fmt.Sprintf("%.3f", remaining.Seconds()), "/bin/sh", "-s"}

		out, err := runWSLCodexDaemonRestart(ctx, script, args...)
		if err != nil {
			for key, value := range vars {
				if key != "PATH" {
					out = strings.ReplaceAll(out, value, "***")
				}
			}
			return ClientReloadActionResult{
				Success: false,
				Error:   formatCodexDaemonRestartError(out, err),
			}
		}
		if err := verifyCodexDaemonRestarted(ctx, env, *current, nil); err != nil {
			return ClientReloadActionResult{
				Success: false,
				Error:   err.Error(),
			}
		}
		return ClientReloadActionResult{
			Success: true,
			Message: i18n.T("t_client_reload_result_daemon_restarted"),
		}
	}

	// Windows 本机守护进程：实时校验目标 PID 确实存活且是 Codex Managed Daemon，
	// 绝不盲信外部传入的 client.DaemonExePath，防止 daemon.pid 被篡改后误执行无关程序。
	processes, verifyErr := openVerifiedReloadProcesses(client, false)
	if verifyErr != nil {
		return ClientReloadActionResult{Error: verifyErr.Error()}
	}
	defer closeReloadProcesses(processes)
	if len(processes) == 0 {
		return reloadClientNotRunning(client)
	}
	prevFT := client.DaemonFiletime
	if prevFT == 0 {
		prevFT = client.PIDFiletimes[processes[0].pid]
	}
	verifiedExePath, ok, idErr := verifyWindowsCodexDaemonProcess(processes[0].pid, prevFT, nil)
	if idErr != nil {
		return ClientReloadActionResult{Error: idErr.Error()}
	}
	if !ok {
		return reloadClientNotRunning(client)
	}

	codexHome := client.DaemonHomeDir
	if codexHome == "" {
		return ClientReloadActionResult{Error: "missing selected Codex home; re-check processes"}
	}
	current, err := readCodexDaemonWindowsCtx(ctx, env, codexHome, nil)
	if err != nil {
		return ClientReloadActionResult{Error: err.Error()}
	}
	if current == nil || current.PID != processes[0].pid || current.RawFiletime != prevFT || !strings.EqualFold(current.ExePath, verifiedExePath) {
		return ClientReloadActionResult{Error: "Codex daemon identity changed; re-check processes"}
	}
	cmd := exec.CommandContext(ctx, verifiedExePath, "app-server", "daemon", "restart")
	cmd.Stdin = nil
	cmd.Env = withEnvOverride(os.Environ(), "CODEX_HOME", codexHome)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		combined := strings.TrimSpace(stderr.String())
		if combined == "" {
			combined = strings.TrimSpace(stdout.String())
		}
		return ClientReloadActionResult{Error: formatCodexDaemonRestartError(combined, fmt.Errorf("Codex daemon restart failed: %w", err))}
	}
	prev := DaemonPIDRecord{PID: processes[0].pid, RawFiletime: prevFT, HomeDir: codexHome}
	if err := verifyCodexDaemonRestarted(ctx, env, prev, &processes[0]); err != nil {
		return ClientReloadActionResult{
			Success: false,
			Error:   err.Error(),
		}
	}
	return ClientReloadActionResult{Success: true, Message: i18n.T("t_client_reload_result_daemon_restarted")}
}

// verifyCodexDaemonRestarted 严格验证旧守护进程已被替换且新的合法 Codex Managed Daemon 已启动存活；
// 严禁在旧进程未变、daemon.pid 损坏/未更新或新进程未存活时虚报重启成功。
func verifyCodexDaemonRestarted(ctx context.Context, env envscan.Environment, prev DaemonPIDRecord, oldWinHandle *verifiedReloadProcess) error {
	if ctx == nil {
		ctx = context.Background()
	}
	verifyBudget := codexDaemonVerifyWindow
	if verifyBudget <= 0 {
		verifyBudget = time.Second
	}
	verifyCtx, cancel := context.WithTimeout(ctx, verifyBudget)
	defer cancel()

	interval := codexDaemonVerifyInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}

	codexHome := strings.TrimSpace(prev.HomeDir)
	if codexHome == "" {
		codexHome = resolveCodexHomeDir(env)
	}
	pidPath := ""
	if codexHome != "" {
		pidPath = filepath.Join(codexHome, "app-server-daemon", "daemon.pid")
	}

	var lastErr error
	sawOldStillRunning := false
	for {
		replaced, stillOld, err := checkCodexDaemonReplacementOnce(verifyCtx, env, pidPath, prev, oldWinHandle)
		if replaced {
			return nil
		}
		sawOldStillRunning = stillOld
		if err != nil && (lastErr == nil || !errors.Is(err, context.DeadlineExceeded)) {
			lastErr = err
		}

		select {
		case <-verifyCtx.Done():
			if ctx.Err() != nil {
				return fmt.Errorf("Codex daemon restart verification timed out: %w", ctx.Err())
			}
			if sawOldStillRunning {
				return fmt.Errorf("Codex daemon restart did not replace PID %d", prev.PID)
			}
			if lastErr != nil {
				return fmt.Errorf("Codex daemon did not reach a verified running state: %v", lastErr)
			}
			return fmt.Errorf("Codex daemon stopped, but a healthy restarted daemon could not be verified")
		case <-time.After(interval):
		}
	}
}

func checkCodexDaemonReplacementOnce(ctx context.Context, env envscan.Environment, pidPath string, prev DaemonPIDRecord, oldWinHandle *verifiedReloadProcess) (replaced bool, oldStillRunning bool, err error) {
	if pidPath == "" {
		return false, false, fmt.Errorf("missing target Codex home")
	}
	raw, readErr := readFileWithContext(ctx, pidPath)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			if env.Kind != envscan.KindWSL && oldWinHandle != nil {
				if exited, exErr := reloadProcessExited(*oldWinHandle); exErr != nil {
					return false, false, exErr
				} else if !exited {
					return false, true, nil
				}
			}
			return false, false, fmt.Errorf("daemon.pid was not published")
		}
		return false, false, readErr
	}
	rec, parseErr := parseCodexDaemonPIDFile(raw)
	if parseErr != nil {
		return false, false, parseErr
	}

	if env.Kind == envscan.KindWSL {
		sameAsOld := rec.PID == prev.PID
		if sameAsOld && rec.ProcessIdentity != nil {
			sameAsOld = rec.ProcessIdentity.BootID == prev.BootID && rec.ProcessIdentity.StartTicks == prev.StartTicks
		}
		if sameAsOld {
			return false, true, nil
		}
		procs, listErr := listWSLReloadProcessesCtx(ctx, env)
		if listErr != nil {
			return false, false, listErr
		}
		for _, proc := range procs {
			if proc.PID == prev.PID && proc.BootID == prev.BootID && proc.StartTicks == prev.StartTicks {
				return false, true, nil
			}
		}
		live, liveErr := readCodexDaemonWindowsCtx(ctx, env, filepath.Dir(filepath.Dir(pidPath)), procs)
		if liveErr != nil {
			return false, false, liveErr
		}
		if live == nil || !live.Alive {
			return false, false, fmt.Errorf("restarted daemon PID %d is not running", rec.PID)
		}
		if live.PID == prev.PID && live.BootID == prev.BootID && live.StartTicks == prev.StartTicks {
			return false, true, nil
		}
		return true, false, nil
	}

	ft, ftErr := strconv.ParseUint(strings.TrimSpace(rec.ProcessStartTime), 10, 64)
	if ftErr != nil || ft == 0 {
		return false, false, fmt.Errorf("invalid restarted daemon creation time")
	}
	if rec.PID == prev.PID && prev.RawFiletime != 0 && ft == prev.RawFiletime {
		return false, true, nil
	}
	if oldWinHandle != nil {
		if exited, exErr := reloadProcessExited(*oldWinHandle); exErr != nil {
			return false, false, exErr
		} else if !exited {
			return false, true, nil
		}
	}
	if _, ok, verErr := verifyWindowsCodexDaemonProcess(rec.PID, ft, nil); verErr != nil {
		return false, false, verErr
	} else if !ok {
		return false, false, fmt.Errorf("restarted daemon PID %d is not a verified Codex daemon", rec.PID)
	}
	return true, false, nil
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
