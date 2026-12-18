//go:build windows

package filelock

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

const (
	dirLockMaxSampleFiles         = 64
	dirLockMaxWalkEntries         = 4096
	dirLockMaxWalkDuration        = 1000 * time.Millisecond
	dirLockMaxProcScan            = 8192
	dirLockMaxModPerProc          = 128
	dirLockMaxProcScanDur         = 1500 * time.Millisecond
	dirLockMaxHandleScanDur       = 1200 * time.Millisecond
	dirLockSingleHandleTimeout    = 20 * time.Millisecond
	dirLockMaxHandlesPerProcess   = 2048
	processBasicInfoClass         = 0
	pebOffsetProcParams64         = 0x20
	procParamsOffsetCWD64         = 0x38
	procParamsOffsetCommandLine64 = 0x70
	systemExtendedHandleInfoClass = 64
	ntStatusInfoLengthMismatch    = 0xC0000004
	finalPathNormalizedVolumeDOS  = 0x0
)

var (
	modNtdllDirLock                     = windows.NewLazySystemDLL("ntdll.dll")
	modKernel32DirLock                  = windows.NewLazySystemDLL("kernel32.dll")
	procNtQueryInformationProcessDL     = modNtdllDirLock.NewProc("NtQueryInformationProcess")
	procNtQuerySystemInformationDL      = modNtdllDirLock.NewProc("NtQuerySystemInformation")
	procGetFinalPathNameByHandleWDL     = modKernel32DirLock.NewProc("GetFinalPathNameByHandleW")
	procCancelSynchronousIoDL           = modKernel32DirLock.NewProc("CancelSynchronousIo")
	dirLockEnumTopWindowsCallbackCached = syscall.NewCallback(dirLockEnumTopWindowsCallback)
)

type processBasicInfo64 struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessId              uintptr
	InheritedFromUniqueProcessId uintptr
}

type unicodeString64 struct {
	Length        uint16
	MaximumLength uint16
	_             uint32
	Buffer        uintptr
}

type systemHandleTableEntryInfoEx struct {
	Object                uintptr
	UniqueProcessId       uintptr
	HandleValue           uintptr
	GrantedAccess         uint32
	CreatorBackTraceIndex uint16
	ObjectTypeIndex       uint16
	HandleAttributes      uint32
	Reserved              uint32
}

type procSnapshotItem struct {
	pid       uint32
	parentPID uint32
	exeName   string
	exePath   string
}

type topWindowSnapshot struct {
	hwnd  uintptr
	pid   uint32
	title string
}

var (
	dirLockWinEnumMu   sync.Mutex
	dirLockWinEnumList []topWindowSnapshot
)

func dirLockEnumTopWindowsCallback(hwnd uintptr, _ uintptr) uintptr {
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	tLen, _, _ := procGetWindowTextLen.Call(hwnd)
	if tLen == 0 || tLen > 2048 {
		return 1
	}
	var pid uint32
	_, _, _ = procGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid <= 4 {
		return 1
	}
	buf := make([]uint16, tLen+1)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return 1
	}
	title := strings.TrimSpace(windows.UTF16ToString(buf[:n]))
	if title != "" {
		dirLockWinEnumList = append(dirLockWinEnumList, topWindowSnapshot{
			hwnd:  hwnd,
			pid:   pid,
			title: title,
		})
	}
	return 1
}

// FindLockingProcesses 查询正在占用指定文件或目录的进程列表（InspectFileLocks 的显式别名，自动支持文件与目录）
func FindLockingProcesses(targetPath string) ([]LockerProcess, error) {
	return InspectFileLocks(targetPath)
}

// inspectDirLocksWindows 针对目录路径综合使用 4 路联合探测：
// 1) 高优先级锁文件抽样批量查询 Windows Restart Manager；
// 2) 全系统进程快照扫描 PEB CurrentDirectory (CWD)、CommandLine（按 Win32 参数边界解析）与 ExePath；
// 3) 内核 File 句柄表有界超时扫描（精准捕获 VS Code File Watcher ReadDirectoryChangesW 目录句柄与深层锁文件，如实标记截断状态）；
// 4) IDE 顶层可见窗口精准复核（仅对已有全路径证据的 IDE 关联唯一无歧义项目窗并强制 WindowCloseOnly，同名多窗歧义一律标记 ManualCloseOnly）。
func inspectDirLocksWindows(absDir string) (InspectReport, error) {
	cleanDir := stripWinExtendedPrefix(filepath.Clean(absDir))
	normDir := normalizeWinDirPrefix(cleanDir)
	if normDir == "" {
		return InspectReport{}, nil
	}
	seen := make(map[uint32]LockerProcess, 16)
	incomplete := false
	dirBaseLow := strings.ToLower(filepath.Base(strings.TrimRight(cleanDir, `\/`)))
	ideSiblingConflict := make(map[uint32]bool)

	// 1. 优先抽样高概率锁文件 + 普通文件（最多 64 个）批量查询 Restart Manager
	sampleFiles := sampleDirFilesBounded(cleanDir, dirLockMaxSampleFiles, dirLockMaxWalkEntries, dirLockMaxWalkDuration)
	if len(sampleFiles) > 0 {
		if rmLockers, err := inspectFilesBatchRM(sampleFiles); err == nil {
			for _, lp := range rmLockers {
				seen[lp.PID] = lp
			}
		} else {
			incomplete = true
		}
	}

	// 2. 全量进程快照：一次枚举收集父子树并检查 ExePath、PEB CWD 与 PEB CommandLine
	procList, procByPID, snapTruncated := snapshotSystemProcessesWindows(dirLockMaxProcScan)
	if len(procList) == 0 || snapTruncated {
		incomplete = true
	}
	procMatches, procIncomplete := scanProcessesUsingDirFromSnapshot(procList, procByPID, normDir, dirBaseLow, ideSiblingConflict, dirLockMaxProcScanDur)
	if procIncomplete {
		incomplete = true
	}
	for _, lp := range procMatches {
		if _, exists := seen[lp.PID]; !exists {
			seen[lp.PID] = lp
		}
	}

	// 3. 内核 File 句柄表有界扫描：捕获目录本身的 FILE_LIST_DIRECTORY 监听句柄（如 VS Code watcher）及未抽样到的深层文件锁
	handleMatches, handleIncomplete := scanOpenFileHandlesInDirWindows(cleanDir, normDir, dirBaseLow, procByPID, seen, ideSiblingConflict, dirLockMaxHandleScanDur)
	if handleIncomplete {
		incomplete = true
	}
	for _, lp := range handleMatches {
		if _, exists := seen[lp.PID]; !exists {
			seen[lp.PID] = lp
		}
	}

	// 4. 对已有全路径占用证据的多窗口 IDE 合并同树句柄并绑定唯一无歧义窗口（绝不凭标题无中生有，绝不强杀共用 IDE）
	enrichAndMatchIDEProjectWindows(cleanDir, normDir, procByPID, seen, ideSiblingConflict)

	out := make([]LockerProcess, 0, len(seen))
	for _, lp := range seen {
		out = append(out, lp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Critical != out[j].Critical {
			return !out[i].Critical
		}
		if (out[i].WindowHandle != 0) != (out[j].WindowHandle != 0) {
			return out[i].WindowHandle != 0
		}
		if out[i].ManualCloseOnly != out[j].ManualCloseOnly {
			return !out[i].ManualCloseOnly
		}
		return out[i].PID < out[j].PID
	})
	return InspectReport{
		Lockers:    out,
		Incomplete: incomplete,
	}, nil
}

func isHighPriorityLockCandidate(relOrBase string) bool {
	low := strings.ToLower(relOrBase)
	switch low {
	case "index", "head", "packed-refs", "config":
		return true
	}
	for _, suf := range []string{
		".lock", ".db", ".sqlite", ".sqlite3", ".wal", ".shm",
		".exe", ".dll", ".node", ".pyd", ".log", ".duckdb",
	} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

func sampleDirFilesBounded(root string, maxFiles, maxEntries int, maxDur time.Duration) []string {
	priority := make([]string, 0, maxFiles)
	regular := make([]string, 0, maxFiles)
	deadline := time.Now().Add(maxDur)
	visited := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		visited++
		if visited > maxEntries || (visited&0x3F == 0 && time.Now().After(deadline)) {
			return fs.SkipAll
		}
		if d.IsDir() {
			nameLow := strings.ToLower(d.Name())
			if nameLow == "objects" && strings.HasSuffix(strings.ToLower(filepath.Dir(p)), `.git`) {
				return fs.SkipDir
			}
			return nil
		}
		if isHighPriorityLockCandidate(d.Name()) {
			priority = append(priority, p)
			if len(priority) >= maxFiles {
				return fs.SkipAll
			}
		} else if len(regular) < maxFiles {
			regular = append(regular, p)
		}
		return nil
	})
	out := priority
	for _, f := range regular {
		if len(out) >= maxFiles {
			break
		}
		out = append(out, f)
	}
	return out
}

func inspectFilesBatchRM(paths []string) ([]LockerProcess, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	var session uint32
	var sessionKey [rmCchSessionKey]uint16
	r1, _, _ := procRmStartSession.Call(
		uintptr(unsafe.Pointer(&session)),
		0,
		uintptr(unsafe.Pointer(&sessionKey[0])),
	)
	if r1 != 0 {
		return nil, i18n.NewError("t_err_filelock_rm_start_failed", "Failed to start Restart Manager session (code {code})", i18n.Args{"code": r1}, nil)
	}
	defer procRmEndSession.Call(uintptr(session))

	ptrs := make([]*uint16, 0, len(paths))
	for _, p := range paths {
		if u16, err := windows.UTF16PtrFromString(p); err == nil {
			ptrs = append(ptrs, u16)
		}
	}
	if len(ptrs) == 0 {
		return nil, nil
	}
	r1, _, _ = procRmRegisterResource.Call(
		uintptr(session),
		uintptr(len(ptrs)),
		uintptr(unsafe.Pointer(&ptrs[0])),
		0, 0,
		0, 0,
	)
	if r1 != 0 {
		return nil, i18n.NewError("t_err_filelock_rm_register_failed", "Failed to register resource path for lock inspection (code {code})", i18n.Args{"code": r1}, nil)
	}

	var needed, count, rebootReasons uint32
	r1, _, _ = procRmGetList.Call(
		uintptr(session),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		0,
		uintptr(unsafe.Pointer(&rebootReasons)),
	)
	if r1 == 0 && needed == 0 {
		return nil, nil
	}
	if r1 != uintptr(errMoreData) && r1 != 0 {
		return nil, i18n.NewError("t_err_filelock_rm_query_failed", "Failed to query locking processes (code {code})", i18n.Args{"code": r1}, nil)
	}

	bufSize := needed + 8
	infos := make([]rmProcessInfo, bufSize)
	count = bufSize
	r1, _, _ = procRmGetList.Call(
		uintptr(session),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&infos[0])),
		uintptr(unsafe.Pointer(&rebootReasons)),
	)
	if r1 != 0 && r1 != uintptr(errMoreData) {
		return nil, i18n.NewError("t_err_filelock_rm_details_failed", "Failed to read locking process details (code {code})", i18n.Args{"code": r1}, nil)
	}

	selfPID := uint32(os.Getpid())
	seen := map[uint32]bool{}
	out := make([]LockerProcess, 0, count)
	for i := uint32(0); i < count; i++ {
		info := infos[i]
		pid := info.Process.ProcessID
		if pid == 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		exePath := queryProcessImagePath(pid)
		name := filepath.Base(exePath)
		if name == "." || name == `\` {
			name = ""
		}
		appName := windows.UTF16ToString(info.AppName[:])
		svcName := windows.UTF16ToString(info.ServiceShortName[:])
		if name == "" && appName != "" {
			name = appName
		}
		startTime := filetimeToUint64(info.Process.ProcessStartTime)
		if startTime == 0 {
			startTime = queryProcessStartTime(pid)
		}
		critical := info.ApplicationType == rmAppCritical || info.ApplicationType == rmAppExplorer || isProtectedSystemProcess(name)
		out = append(out, LockerProcess{
			PID:         pid,
			StartTime:   startTime,
			Name:        name,
			AppName:     appName,
			ExePath:     exePath,
			ServiceName: svcName,
			AppType:     rmAppTypeLabel(info.ApplicationType),
			Critical:    critical,
			IsSelf:      pid == selfPID,
		})
	}
	return out, nil
}

func snapshotSystemProcessesWindows(maxProcs int) ([]procSnapshotItem, map[uint32]procSnapshotItem, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, nil, true
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, nil, true
	}
	list := make([]procSnapshotItem, 0, 256)
	byPID := make(map[uint32]procSnapshotItem, 256)
	truncated := true
	for count := 0; count < maxProcs; count++ {
		pid := pe.ProcessID
		if pid > 0 {
			item := procSnapshotItem{
				pid:       pid,
				parentPID: pe.ParentProcessID,
				exeName:   windows.UTF16ToString(pe.ExeFile[:]),
			}
			list = append(list, item)
			byPID[pid] = item
		}
		pe.Size = uint32(unsafe.Sizeof(pe))
		if err := windows.Process32Next(snap, &pe); err != nil {
			truncated = false
			break
		}
	}
	return list, byPID, truncated
}

func scanProcessesUsingDirFromSnapshot(
	procList []procSnapshotItem,
	procByPID map[uint32]procSnapshotItem,
	normDir string,
	dirBaseLow string,
	ideSiblingConflict map[uint32]bool,
	maxDur time.Duration,
) ([]LockerProcess, bool) {
	if len(procList) == 0 || normDir == "" {
		return nil, false
	}
	selfPID := uint32(os.Getpid())
	deadline := time.Now().Add(maxDur)
	incomplete := false
	var matches []LockerProcess
	var moduleCandidates []procSnapshotItem

	// 第一趟：极速扫描全部进程的 ExePath、PEB CWD 与 PEB CommandLine（零 TH32CS_SNAPMODULE 重锁开销）
	for i := range procList {
		if i&0x1F == 0 && time.Now().After(deadline) {
			incomplete = true
			break
		}
		item := procList[i]
		pid := item.pid
		if pid <= 4 {
			continue
		}
		exePath := queryProcessImagePath(pid)
		item.exePath = exePath
		matchedReason := ""

		cwd, cmdLine := queryProcessPEBPaths64(pid)
		if !isCoreSystemDaemonSkip(item.exeName) && exePath == "" && cwd == "" && cmdLine == "" {
			incomplete = true
		}
		if isIDEWindowHostExe(item.exeName) && dirBaseLow != "" && cmdLine != "" {
			if commandLineReferencesSameBaseOtherDirWin(cmdLine, normDir, dirBaseLow) {
				rootPID := findRootIDEHostPID(pid, procByPID)
				ideSiblingConflict[rootPID] = true
			}
		}

		if exePath != "" && isPathInsideDirWin(exePath, normDir) {
			matchedReason = "module"
		} else if cwd != "" && isPathInsideDirWin(cwd, normDir) {
			matchedReason = "cwd"
		} else if cmdLine != "" && shouldTrustCommandLineDirMatch(item.exeName, cmdLine) && commandLineReferencesDirWin(cmdLine, normDir) {
			// 启动参数可能已过时，仅提高句柄扫描优先级，不能单凭 argv 关窗或终止进程。
			if !isCoreSystemDaemonSkip(item.exeName) {
				procByPID[pid] = item
				moduleCandidates = append(moduleCandidates, item)
			}
		} else if !isCoreSystemDaemonSkip(item.exeName) {
			moduleCandidates = append(moduleCandidates, item)
		}

		if matchedReason != "" {
			name := item.exeName
			if name == "" && exePath != "" {
				name = filepath.Base(exePath)
			}
			appType := i18n.T("t_filelock_dir_match_module")
			switch matchedReason {
			case "cwd":
				appType = i18n.T("t_filelock_dir_match_cwd")
			}
			matches = append(matches, LockerProcess{
				PID:             pid,
				StartTime:       queryProcessStartTime(pid),
				Name:            name,
				AppName:         friendlyProcessAppName(name),
				ExePath:         exePath,
				AppType:         appType,
				WindowCloseOnly: isIDEWindowHostExe(name),
				Critical:        isProtectedSystemProcess(name),
				IsSelf:          pid == selfPID,
			})
		}
	}

	// 第二趟：若有剩余时间预算，对可能从项目目录加载了本地 .dll/.node/.pyd 的开发运行时补查模块表
	for i := range moduleCandidates {
		if time.Now().After(deadline) {
			incomplete = true
			break
		}
		item := moduleCandidates[i]
		if !isLikelyNativeModuleHost(item.exeName) {
			continue
		}
		if hasLoadedModuleInsideDir(item.pid, normDir, dirLockMaxModPerProc) {
			name := item.exeName
			if name == "" && item.exePath != "" {
				name = filepath.Base(item.exePath)
			}
			matches = append(matches, LockerProcess{
				PID:             item.pid,
				StartTime:       queryProcessStartTime(item.pid),
				Name:            name,
				AppName:         friendlyProcessAppName(name),
				ExePath:         item.exePath,
				AppType:         i18n.T("t_filelock_dir_match_module"),
				WindowCloseOnly: isIDEWindowHostExe(name),
				Critical:        isProtectedSystemProcess(name),
				IsSelf:          item.pid == selfPID,
			})
		}
	}
	return matches, incomplete
}

// shouldTrustCommandLineDirMatch 避免将多窗口共享主进程的 IDE（如根 Code.exe）仅凭历史启动参数误判为仍打开该项目；
// 根 IDE 主进程交由内核打开句柄扫描与实时可见顶层窗口标题精确判定，带 --type= 的子进程与普通 CLI 工具正常检查命令行。
func shouldTrustCommandLineDirMatch(exeName, cmdLine string) bool {
	if !isMultiWindowIDEExe(exeName) {
		return true
	}
	return strings.Contains(strings.ToLower(cmdLine), "--type=")
}

func isMultiWindowIDEExe(exeName string) bool {
	switch strings.ToLower(strings.TrimSpace(exeName)) {
	case "code.exe", "code - insiders.exe", "cursor.exe", "windsurf.exe", "kiro.exe", "antigravity.exe", "vscodium.exe":
		return true
	default:
		return false
	}
}

func isCoreSystemDaemonSkip(exeName string) bool {
	switch strings.ToLower(strings.TrimSpace(exeName)) {
	case "", "system", "idle", "registry", "memcompression", "smss.exe", "csrss.exe",
		"wininit.exe", "winlogon.exe", "services.exe", "lsass.exe", "svchost.exe",
		"dwm.exe", "fontdrvhost.exe", "sihost.exe", "taskhostw.exe", "ctfmon.exe",
		"searchindexer.exe", "spoolsv.exe", "audiodg.exe", "WmiPrvSE.exe", "wmiprvse.exe":
		return true
	default:
		return false
	}
}

func isLikelyNativeModuleHost(exeName string) bool {
	switch strings.ToLower(strings.TrimSpace(exeName)) {
	case "node.exe", "bun.exe", "deno.exe", "python.exe", "pythonw.exe", "java.exe", "javaw.exe",
		"dotnet.exe", "ruby.exe", "php.exe", "electron.exe", "code.exe", "cursor.exe", "windsurf.exe", "kiro.exe":
		return true
	default:
		return false
	}
}

func isPriorityDevProcess(exeName string) bool {
	if isMultiWindowIDEExe(exeName) || isLikelyNativeModuleHost(exeName) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(exeName)) {
	case "git.exe", "rg.exe", "go.exe", "gopls.exe", "cargo.exe", "rustc.exe", "rust-analyzer.exe",
		"pwsh.exe", "powershell.exe", "cmd.exe", "wsl.exe", "wslhost.exe", "bash.exe",
		"idea64.exe", "goland64.exe", "webstorm64.exe", "pycharm64.exe", "rustrover64.exe",
		"clion64.exe", "rider64.exe", "devenv.exe", "msbuild.exe", "clangd.exe", "explorer.exe":
		return true
	default:
		return false
	}
}

func friendlyProcessAppName(exeName string) string {
	switch strings.ToLower(strings.TrimSpace(exeName)) {
	case "code.exe":
		return "Visual Studio Code"
	case "code - insiders.exe":
		return "VS Code Insiders"
	case "cursor.exe":
		return "Cursor"
	case "windsurf.exe":
		return "Windsurf"
	case "kiro.exe":
		return "Kiro"
	case "antigravity.exe":
		return "Antigravity"
	case "pwsh.exe", "powershell.exe":
		return "PowerShell"
	case "cmd.exe":
		return "Command Prompt"
	case "node.exe":
		return "Node.js"
	case "git.exe":
		return "Git"
	case "gopls.exe":
		return "Go Language Server (gopls)"
	case "explorer.exe":
		return "Windows Explorer"
	default:
		return exeName
	}
}

// commandLineReferencesDirWin 按 Win32 引号与参数转义规则逐个拆解进程命令行参数，
// 精确判断任一参数路径（含反斜杠、正斜杠与 file:/// URL 编码路径）是否位于 normDir 内，
// 杜绝将带空格的兄弟路径（如 "D:\code\api backup\server.js"）误判为 "D:\code\api" 的占用。
func commandLineReferencesDirWin(cmdLine, normDir string) bool {
	if normDir == "" || strings.TrimSpace(cmdLine) == "" {
		return false
	}
	args := splitWindowsCommandLineArgs(cmdLine)
	for i, arg := range args {
		if i == 0 {
			// argv[0] 可执行文件本身已由 ExePath 精确判定，此处仍支持无 ExePath 场景
			if cand := decodeCommandArgCandidatePath(arg); cand != "" && isPathInsideDirWin(cand, normDir) {
				return true
			}
			continue
		}
		if args[i-1] == "-cp" || args[i-1] == "-classpath" || args[i-1] == "--class-path" {
			for _, part := range strings.Split(arg, ";") {
				if cand := decodeCommandArgCandidatePath(part); cand != "" && isPathInsideDirWin(cand, normDir) {
					return true
				}
			}
			continue
		}
		for _, cand := range extractCandidatePathsFromArg(arg) {
			if isPathInsideDirWin(cand, normDir) {
				return true
			}
		}
	}
	return false
}

func commandLineReferencesSameBaseOtherDirWin(cmdLine, normDir, dirBaseLow string) bool {
	if normDir == "" || dirBaseLow == "" || strings.TrimSpace(cmdLine) == "" {
		return false
	}
	args := splitWindowsCommandLineArgs(cmdLine)
	for i := 1; i < len(args); i++ {
		for _, cand := range extractCandidatePathsFromArg(args[i]) {
			if pathHasSameBaseOutsideTarget(cand, normDir, dirBaseLow) {
				return true
			}
		}
	}
	return false
}

func pathHasSameBaseOutsideTarget(candidate, normDir, dirBaseLow string) bool {
	c := normalizeWinDirPrefix(candidate)
	if c == "" || isPathInsideDirWin(c, normDir) {
		return false
	}
	cur := c
	for depth := 0; depth < 6 && cur != "" && cur != "." && cur != `\`; depth++ {
		base := filepath.Base(cur)
		if base == dirBaseLow && cur != normDir {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

func extractCandidatePathsFromArg(arg string) []string {
	s := strings.TrimSpace(arg)
	if s == "" {
		return nil
	}
	vals := []string{s}
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") {
		if eq := strings.IndexByte(s, '='); eq > 0 && eq+1 < len(s) {
			vals = append(vals, strings.Trim(s[eq+1:], `"'`))
		}
	}
	var out []string
	for _, v := range vals {
		if p := decodeCommandArgCandidatePath(v); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func decodeCommandArgCandidatePath(raw string) string {
	v := strings.Trim(strings.TrimSpace(raw), `"'`)
	if v == "" {
		return ""
	}
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "file://") {
		u, err := url.Parse(v)
		if err == nil {
			p := u.Path
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				return `\\` + u.Host + strings.ReplaceAll(p, "/", `\`)
			}
			p = strings.TrimPrefix(p, "/")
			return strings.ReplaceAll(p, "/", `\`)
		}
		return ""
	}
	if (len(v) >= 2 && v[1] == ':') || strings.HasPrefix(v, `\\`) || strings.HasPrefix(v, "//") {
		return strings.ReplaceAll(v, "/", `\`)
	}
	return ""
}

// splitWindowsCommandLineArgs 遵循 Win32 CommandLineToArgvW 引号与反斜杠转义规范切分参数，保留引号内部空格。
func splitWindowsCommandLineArgs(cmdLine string) []string {
	var args []string
	var cur strings.Builder
	inQuotes := false
	hasToken := false
	n := len(cmdLine)
	for i := 0; i < n; {
		ch := cmdLine[i]
		if !inQuotes && (ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			i++
			continue
		}
		hasToken = true
		if ch == '\\' {
			bsCount := 0
			for i < n && cmdLine[i] == '\\' {
				bsCount++
				i++
			}
			if i < n && cmdLine[i] == '"' {
				for k := 0; k < bsCount/2; k++ {
					cur.WriteByte('\\')
				}
				if bsCount%2 == 0 {
					inQuotes = !inQuotes
				} else {
					cur.WriteByte('"')
				}
				i++
				continue
			}
			for k := 0; k < bsCount; k++ {
				cur.WriteByte('\\')
			}
			continue
		}
		if ch == '"' {
			if inQuotes && i+1 < n && cmdLine[i+1] == '"' {
				cur.WriteByte('"')
				i += 2
				continue
			}
			inQuotes = !inQuotes
			i++
			continue
		}
		cur.WriteByte(ch)
		i++
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args
}

func hasLoadedModuleInsideDir(pid uint32, normDir string, maxMods int) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPMODULE|windows.TH32CS_SNAPMODULE32, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)

	var me windows.ModuleEntry32
	me.Size = uint32(unsafe.Sizeof(me))
	if err := windows.Module32First(snap, &me); err != nil {
		return false
	}
	for count := 0; count < maxMods; count++ {
		modPath := windows.UTF16ToString(me.ExePath[:])
		if modPath != "" && isPathInsideDirWin(modPath, normDir) {
			return true
		}
		me.Size = uint32(unsafe.Sizeof(me))
		if err := windows.Module32Next(snap, &me); err != nil {
			break
		}
	}
	return false
}

// queryProcessPEBPaths64 在 64 位 Windows 上单次打开目标进程只读查询 PEB CurrentDirectory 与 CommandLine。
func queryProcessPEBPaths64(pid uint32) (cwd, cmdLine string) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return "", ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return "", ""
	}
	defer windows.CloseHandle(h)

	var pbi processBasicInfo64
	var retLen uint32
	r1, _, _ := procNtQueryInformationProcessDL.Call(
		uintptr(h),
		uintptr(processBasicInfoClass),
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 != 0 || pbi.PebBaseAddress == 0 {
		return "", ""
	}

	var procParamsPtr uintptr
	var readBytes uintptr
	if err := windows.ReadProcessMemory(
		h,
		pbi.PebBaseAddress+pebOffsetProcParams64,
		(*byte)(unsafe.Pointer(&procParamsPtr)),
		unsafe.Sizeof(procParamsPtr),
		&readBytes,
	); err != nil || procParamsPtr == 0 {
		return "", ""
	}

	cwd = stripWinExtendedPrefix(readRemoteUnicodeString64(h, procParamsPtr+procParamsOffsetCWD64, 4096))
	cmdLine = readRemoteUnicodeString64(h, procParamsPtr+procParamsOffsetCommandLine64, 16384)
	return cwd, cmdLine
}

func readRemoteUnicodeString64(h windows.Handle, addr uintptr, maxBytes uint16) string {
	var us unicodeString64
	var readBytes uintptr
	if err := windows.ReadProcessMemory(
		h,
		addr,
		(*byte)(unsafe.Pointer(&us)),
		unsafe.Sizeof(us),
		&readBytes,
	); err != nil || us.Buffer == 0 || us.Length == 0 || us.Length > maxBytes || us.Length%2 != 0 {
		return ""
	}
	u16Buf := make([]uint16, us.Length/2)
	if err := windows.ReadProcessMemory(
		h,
		us.Buffer,
		(*byte)(unsafe.Pointer(&u16Buf[0])),
		uintptr(us.Length),
		&readBytes,
	); err != nil {
		return ""
	}
	return windows.UTF16ToString(u16Buf)
}

type handlePathReq struct {
	h    windows.Handle
	resp chan string
}

// scanOpenFileHandlesInDirWindows 通过 NtQuerySystemInformation(SystemExtendedHandleInformation)
// 精确扫描持有目标目录本身（如 VS Code ReadDirectoryChangesW 目录监听句柄）或任意子文件句柄的进程，
// 配合绑定 OS 线程的超时断路器 + CancelSynchronousIo 彻底避免在阻塞管道句柄上挂起。
func scanOpenFileHandlesInDirWindows(
	cleanDir, normDir, dirBaseLow string,
	procByPID map[uint32]procSnapshotItem,
	alreadySeen map[uint32]LockerProcess,
	ideSiblingConflict map[uint32]bool,
	maxDur time.Duration,
) ([]LockerProcess, bool) {
	if unsafe.Sizeof(uintptr(0)) != 8 || normDir == "" {
		return nil, true
	}
	u16Dir, err := windows.UTF16PtrFromString(cleanDir)
	if err != nil {
		return nil, true
	}
	// 先打开目标目录自身的只读属性句柄，用于零硬编码动态校准当前内核的 File ObjectTypeIndex
	probeH, err := windows.CreateFile(
		u16Dir,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, !os.IsNotExist(err)
	}
	probeClosed := false
	closeProbe := func() {
		if !probeClosed {
			probeClosed = true
			_ = windows.CloseHandle(probeH)
		}
	}
	defer closeProbe()

	bufSize := uint32(4 * 1024 * 1024)
	var buf []byte
	var status uintptr
	for attempt := 0; attempt < 5; attempt++ {
		buf = make([]byte, bufSize)
		var retLen uint32
		status, _, _ = procNtQuerySystemInformationDL.Call(
			uintptr(systemExtendedHandleInfoClass),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(bufSize),
			uintptr(unsafe.Pointer(&retLen)),
		)
		if status != ntStatusInfoLengthMismatch {
			break
		}
		next := retLen + 1024*1024
		if next <= bufSize {
			next = bufSize * 2
		}
		if next > 64*1024*1024 {
			return nil, true
		}
		bufSize = next
	}
	closeProbe()
	if status != 0 || len(buf) < 16 {
		return nil, true
	}

	headerSize := 2 * unsafe.Sizeof(uintptr(0))
	entrySize := unsafe.Sizeof(systemHandleTableEntryInfoEx{})
	count := *(*uintptr)(unsafe.Pointer(&buf[0]))
	maxPossible := (uintptr(len(buf)) - headerSize) / entrySize
	if count == 0 || count > maxPossible {
		return nil, true
	}
	entries := unsafe.Slice(
		(*systemHandleTableEntryInfoEx)(unsafe.Add(unsafe.Pointer(&buf[0]), headerSize)),
		int(count),
	)

	selfPID := uint32(os.Getpid())
	fileTypeIndex := uint16(0)
	foundFileType := false
	for i := range entries {
		if entries[i].UniqueProcessId == uintptr(selfPID) && entries[i].HandleValue == uintptr(probeH) {
			fileTypeIndex = entries[i].ObjectTypeIndex
			foundFileType = true
			break
		}
	}
	if !foundFileType {
		return nil, true
	}

	type pidHandlesGroup struct {
		pid      uint32
		exeName  string
		isIDE    bool
		priority bool
		handles  []uintptr
	}
	incomplete := false
	byPID := make(map[uint32]*pidHandlesGroup, 64)
	for i := range entries {
		e := &entries[i]
		if e.ObjectTypeIndex != fileTypeIndex {
			continue
		}
		pid := uint32(e.UniqueProcessId)
		if pid <= 4 || pid == selfPID {
			continue
		}
		pInfo := procByPID[pid]
		isIDE := isIDEWindowHostExe(pInfo.exeName)
		if _, hit := alreadySeen[pid]; hit && !isIDE {
			continue
		}
		if isCoreSystemDaemonSkip(pInfo.exeName) {
			continue
		}
		grp := byPID[pid]
		if grp == nil {
			grp = &pidHandlesGroup{
				pid:      pid,
				exeName:  pInfo.exeName,
				isIDE:    isIDE,
				priority: pInfo.exePath != "" || isPriorityDevProcess(pInfo.exeName),
				handles:  make([]uintptr, 0, 16),
			}
			byPID[pid] = grp
		}
		if len(grp.handles) < dirLockMaxHandlesPerProcess {
			grp.handles = append(grp.handles, e.HandleValue)
		} else {
			incomplete = true
		}
	}
	if len(byPID) == 0 {
		return nil, incomplete
	}

	groups := make([]*pidHandlesGroup, 0, len(byPID))
	for _, g := range byPID {
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].priority != groups[j].priority {
			return groups[i].priority
		}
		return groups[i].pid < groups[j].pid
	})

	reqCh := make(chan handlePathReq)
	stopCh := make(chan struct{})
	threadReady := make(chan windows.Handle, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		var realThread windows.Handle
		_ = windows.DuplicateHandle(
			windows.CurrentProcess(),
			windows.CurrentThread(),
			windows.CurrentProcess(),
			&realThread,
			0,
			false,
			windows.DUPLICATE_SAME_ACCESS,
		)
		threadReady <- realThread
		for {
			select {
			case <-stopCh:
				return
			case req := <-reqCh:
				path := queryDiskHandleFinalPath(req.h)
				_ = windows.CloseHandle(req.h)
				req.resp <- path
			}
		}
	}()
	workerThread := <-threadReady
	defer func() {
		close(stopCh)
		if workerThread != 0 {
			_ = windows.CloseHandle(workerThread)
		}
	}()

	selfProc := windows.CurrentProcess()
	deadline := time.Now().Add(maxDur)
	var out []LockerProcess

	for _, grp := range groups {
		if time.Now().After(deadline) {
			incomplete = true
			break
		}
		hProc, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, grp.pid)
		if err != nil {
			if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				incomplete = true
			}
			continue
		}
		_, wasAlreadySeen := alreadySeen[grp.pid]
		matched := wasAlreadySeen
		abortedWorker := false
		ideRoot := uint32(0)
		if grp.isIDE && dirBaseLow != "" {
			ideRoot = findRootIDEHostPID(grp.pid, procByPID)
		}
		for _, hv := range grp.handles {
			if time.Now().After(deadline) {
				incomplete = true
				break
			}
			var hDup windows.Handle
			if derr := windows.DuplicateHandle(
				hProc,
				windows.Handle(hv),
				selfProc,
				&hDup,
				windows.FILE_READ_ATTRIBUTES,
				false,
				0,
			); derr != nil {
				if !errors.Is(derr, windows.ERROR_INVALID_HANDLE) {
					incomplete = true
				}
				continue
			}
			respCh := make(chan string, 1)
			select {
			case reqCh <- handlePathReq{h: hDup, resp: respCh}:
			case <-time.After(dirLockSingleHandleTimeout):
				_ = windows.CloseHandle(hDup)
				abortedWorker = true
			}
			if abortedWorker {
				incomplete = true
				break
			}
			var resolved string
			select {
			case resolved = <-respCh:
			case <-time.After(dirLockSingleHandleTimeout):
				if workerThread != 0 {
					_, _, _ = procCancelSynchronousIoDL.Call(uintptr(workerThread))
				}
				select {
				case resolved = <-respCh:
				case <-time.After(8 * time.Millisecond):
					abortedWorker = true
				}
			}
			if abortedWorker {
				incomplete = true
				break
			}
			if resolved == "" {
				continue
			}
			if grp.isIDE && ideRoot != 0 && !ideSiblingConflict[ideRoot] && pathHasSameBaseOutsideTarget(resolved, normDir, dirBaseLow) {
				ideSiblingConflict[ideRoot] = true
			}
			if !matched && isPathInsideDirWin(resolved, normDir) {
				matched = true
				if !grp.isIDE || ideSiblingConflict[ideRoot] {
					break
				}
			}
		}
		_ = windows.CloseHandle(hProc)
		if matched && !wasAlreadySeen {
			exePath := queryProcessImagePath(grp.pid)
			name := grp.exeName
			if name == "" && exePath != "" {
				name = filepath.Base(exePath)
			}
			out = append(out, LockerProcess{
				PID:             grp.pid,
				StartTime:       queryProcessStartTime(grp.pid),
				Name:            name,
				AppName:         friendlyProcessAppName(name),
				ExePath:         exePath,
				AppType:         i18n.T("t_filelock_dir_match_handle"),
				WindowCloseOnly: isIDEWindowHostExe(name),
				Critical:        isProtectedSystemProcess(name),
				IsSelf:          false,
			})
		}
		if abortedWorker {
			break
		}
	}
	return out, incomplete
}

func queryDiskHandleFinalPath(h windows.Handle) string {
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		return ""
	}
	var stackBuf [520]uint16
	n, _, _ := procGetFinalPathNameByHandleWDL.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&stackBuf[0])),
		uintptr(len(stackBuf)),
		finalPathNormalizedVolumeDOS,
	)
	if n == 0 {
		return ""
	}
	if int(n) < len(stackBuf) {
		return stripWinExtendedPrefix(windows.UTF16ToString(stackBuf[:n]))
	}
	heapBuf := make([]uint16, n+1)
	n2, _, _ := procGetFinalPathNameByHandleWDL.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&heapBuf[0])),
		uintptr(len(heapBuf)),
		finalPathNormalizedVolumeDOS,
	)
	if n2 == 0 || int(n2) >= len(heapBuf) {
		return ""
	}
	return stripWinExtendedPrefix(windows.UTF16ToString(heapBuf[:n2]))
}

func listVisibleTopWindows() []topWindowSnapshot {
	dirLockWinEnumMu.Lock()
	defer dirLockWinEnumMu.Unlock()
	dirLockWinEnumList = dirLockWinEnumList[:0]
	_, _, _ = procEnumWindows.Call(dirLockEnumTopWindowsCallbackCached, 0)
	out := make([]topWindowSnapshot, len(dirLockWinEnumList))
	copy(out, dirLockWinEnumList)
	dirLockWinEnumList = dirLockWinEnumList[:0]
	return out
}

// enrichAndMatchIDEProjectWindows 仅对已有全路径占用证据（句柄/CWD/命令行）的多窗口 IDE 进程进行同树归并与唯一窗口复核：
// - 绝不凭窗口标题凭空生成占用项；
// - 绝不对非 IDE 工作子进程（如 node.exe）挂接 IDE 窗口句柄；
// - 仅当同一 IDE 树中恰有一个窗口的项目路径完整匹配时，才绑定 WindowCloseOnly 窗口句柄；
// - 任何多窗同名歧义或无法唯一定位窗口的情况一律设为 ManualCloseOnly=true，引导用户在 IDE 中手动关闭对应项目窗口。
func enrichAndMatchIDEProjectWindows(
	cleanDir, normDir string,
	procByPID map[uint32]procSnapshotItem,
	seen map[uint32]LockerProcess,
	ideSiblingConflict map[uint32]bool,
) {
	if len(seen) == 0 {
		return
	}
	dirBase := filepath.Base(strings.TrimRight(cleanDir, `\/`))
	if dirBase == "" || dirBase == "." || dirBase == `\` || strings.HasSuffix(dirBase, ":") {
		return
	}

	// 收集 seen 中属于多窗口 IDE 自身的进程（不含终端内派生的独立 node.exe / python.exe），按 IDE 根主进程归并
	ideChildrenByRoot := make(map[uint32][]uint32)
	for pid, lp := range seen {
		name := lp.Name
		if name == "" {
			name = procByPID[pid].exeName
		}
		if !isIDEWindowHostExe(name) {
			continue
		}
		rootPID := findRootIDEHostPID(pid, procByPID)
		ideChildrenByRoot[rootPID] = append(ideChildrenByRoot[rootPID], pid)
	}
	if len(ideChildrenByRoot) == 0 {
		return
	}

	windowsList := listVisibleTopWindows()
	selfPID := uint32(os.Getpid())

	// 统计全局可见 IDE 窗口中项目根段命中 dirBase 的窗口数，防止不同 IDE 实例或同实例多窗口同名误关
	var allIDEWindows []topWindowSnapshot
	for _, w := range windowsList {
		if w.pid == selfPID {
			continue
		}
		if isIDEWindowHostExe(procByPID[w.pid].exeName) {
			allIDEWindows = append(allIDEWindows, w)
		}
	}

	for rootPID, memberPIDs := range ideChildrenByRoot {
		rootInfo := procByPID[rootPID]
		exeName := rootInfo.exeName
		var baseLP LockerProcess
		if existing, ok := seen[rootPID]; ok {
			baseLP = existing
		} else {
			first := seen[memberPIDs[0]]
			exePath := queryProcessImagePath(rootPID)
			if exeName == "" {
				exeName = first.Name
			}
			baseLP = LockerProcess{
				PID:       rootPID,
				StartTime: queryProcessStartTime(rootPID),
				Name:      exeName,
				AppName:   friendlyProcessAppName(exeName),
				ExePath:   firstNonEmptyStr(exePath, first.ExePath),
				AppType:   first.AppType,
				Critical:  isProtectedSystemProcess(exeName),
				IsSelf:    rootPID == selfPID,
			}
		}
		if exeName == "" {
			exeName = baseLP.Name
		}

		// 移除归并到同一 IDE 主进程下的内部子进程（fileWatcher / extensionHost），保留单条清晰的 IDE 项目占用记录
		for _, mpid := range memberPIDs {
			delete(seen, mpid)
		}

		var matches []topWindowSnapshot
		for _, w := range allIDEWindows {
			if findRootIDEHostPID(w.pid, procByPID) != rootPID || !strings.EqualFold(procByPID[w.pid].exeName, exeName) {
				continue
			}
			if full, _ := matchIDEWindowToTargetDir(w.title, cleanDir, normDir, exeName); full {
				matches = append(matches, w)
			}
		}
		baseLP.WindowCloseOnly = true
		baseLP.ManualCloseOnly = true
		baseLP.WindowHandle = 0
		baseLP.WindowTitle = ""
		baseLP.AppName = friendlyProcessAppName(exeName)
		if len(matches) == 1 {
			w := matches[0]
			if st := queryProcessStartTime(w.pid); st != 0 {
				baseLP.PID = w.pid
				baseLP.StartTime = st
				baseLP.WindowHandle = w.hwnd
				baseLP.WindowTitle = w.title
				baseLP.ManualCloseOnly = false
				baseLP.AppName += " — " + dirBase
			}
		}
		seen[baseLP.PID] = baseLP
	}
}

func firstNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func findRootIDEHostPID(pid uint32, procByPID map[uint32]procSnapshotItem) uint32 {
	cur := pid
	root := pid
	for hop := 0; hop < 8 && cur > 4; hop++ {
		pInfo, ok := procByPID[cur]
		if !ok {
			break
		}
		if isIDEWindowHostExe(pInfo.exeName) {
			root = cur
		}
		if pInfo.parentPID <= 4 || pInfo.parentPID == cur {
			break
		}
		parentInfo, pok := procByPID[pInfo.parentPID]
		if !pok || !isIDEWindowHostExe(parentInfo.exeName) {
			break
		}
		cur = pInfo.parentPID
		root = cur
	}
	return root
}

func isIDEWindowHostExe(exeName string) bool {
	if isMultiWindowIDEExe(exeName) {
		return true
	}
	return isJetBrainsOrVSExe(exeName)
}

func isJetBrainsOrVSExe(exeName string) bool {
	switch strings.ToLower(strings.TrimSpace(exeName)) {
	case "idea64.exe", "goland64.exe", "webstorm64.exe", "pycharm64.exe",
		"rustrover64.exe", "clion64.exe", "rider64.exe", "phpstorm64.exe", "devenv.exe":
		return true
	default:
		return false
	}
}

// matchIDEWindowToTargetDir 严格区分「窗口标题含完整目标路径（无歧义）」与「仅项目根段匹配（需结合唯一性校验）」：
// - 绝不把打开的文件名段（parts[0] in "api - other_proj - Visual Studio Code"）当作项目名；
// - 绝不剥离 [WSL: ...] / [SSH: ...] 远程后缀去误匹配本地目录。
func matchIDEWindowToTargetDir(title, cleanDir, normDir, exeName string) (fullPathMatch bool, rootSegMatch bool) {
	title = strings.TrimSpace(title)
	if title == "" || normDir == "" {
		return false, false
	}
	if windowTitleContainsFullDir(title, normDir, exeName) {
		return true, false
	}
	dirBase := filepath.Base(strings.TrimRight(cleanDir, `\/`))
	if dirBase == "" || dirBase == "." || dirBase == `\` {
		return false, false
	}
	wslDistro := extractWSLDistroFromWinPath(cleanDir)
	projSeg := extractIDEWindowProjectKey(title, exeName)
	if projSeg == "" {
		return false, false
	}
	if wslDistro != "" {
		wantRemote := strings.ToLower(dirBase + " [wsl: " + wslDistro + "]")
		return false, strings.ToLower(projSeg) == wantRemote
	}
	// 本地路径严禁匹配带 [WSL: ...] / [SSH: ...] / [Dev Container: ...] 远程标识的窗口
	if strings.Contains(projSeg, "[") {
		return false, false
	}
	return false, strings.EqualFold(projSeg, dirBase)
}

func windowTitleContainsFullDir(title, normDir, exeName string) bool {
	// 仅接受完整项目路径段或 JetBrains 项目标题中的完整路径括号，文件名和路径前缀没有授权含义。
	seg := extractIDEWindowProjectKey(title, exeName)
	if isJetBrainsOrVSExe(exeName) {
		first := strings.Split(strings.NewReplacer(" — ", " - ", " – ", " - ").Replace(title), " - ")[0]
		if i := strings.LastIndex(first, " ["); i > 0 && strings.HasSuffix(first, "]") {
			seg = first[i+2 : len(first)-1]
		}
	}
	seg = strings.Trim(strings.TrimSpace(seg), "\"")
	return filepath.IsAbs(seg) && normalizeWinDirPrefix(seg) == normDir
}

func extractWSLDistroFromWinPath(cleanDir string) string {
	s := strings.ReplaceAll(strings.TrimSpace(cleanDir), "/", `\`)
	low := strings.ToLower(s)
	var rest string
	switch {
	case strings.HasPrefix(low, `\\wsl.localhost\`):
		rest = s[len(`\\wsl.localhost\`):]
	case strings.HasPrefix(low, `\\wsl$\`):
		rest = s[len(`\\wsl$\`):]
	default:
		return ""
	}
	rest = strings.Trim(rest, `\`)
	if slash := strings.IndexByte(rest, '\\'); slash > 0 {
		return rest[:slash]
	}
	return rest
}

// extractIDEWindowProjectKey 从 IDE 顶层窗口标题中仅提取「项目/工作区根标识段」（保留 [WSL: ...] 远程环境标签，忽略活动编辑文件名）。
func extractIDEWindowProjectKey(title, exeName string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	normalized := strings.ReplaceAll(title, " — ", " - ")
	normalized = strings.ReplaceAll(normalized, " – ", " - ")
	parts := strings.Split(normalized, " - ")
	if len(parts) < 2 {
		return ""
	}
	lastSeg := parts[len(parts)-1]
	if !isKnownIDEProductSuffix(lastSeg, exeName) {
		if isJetBrainsOrVSExe(exeName) {
			seg := strings.TrimLeft(strings.TrimSpace(parts[0]), "●•* ")
			if bracket := strings.Index(seg, " ["); bracket > 0 {
				seg = strings.TrimSpace(seg[:bracket])
			}
			return seg
		}
		return ""
	}
	var rawProj string
	if isJetBrainsOrVSExe(exeName) {
		rawProj = parts[0]
		if bracket := strings.Index(rawProj, " ["); bracket > 0 {
			rawProj = strings.TrimSpace(rawProj[:bracket])
		}
	} else {
		// VS Code / Cursor / Windsurf / VSCodium 标准标题结构："<editor> - <rootName> - <Product>" 或 "<rootName> - <Product>"
		// 项目根名称严格位于产品名前一段 parts[len(parts)-2]，绝不匹配前序 parts[0] 的文件名！
		rawProj = parts[len(parts)-2]
	}
	seg := strings.TrimSpace(rawProj)
	seg = strings.TrimLeft(seg, "●•* ")
	if strings.HasSuffix(strings.ToLower(seg), " (workspace)") {
		seg = strings.TrimSpace(seg[:len(seg)-len(" (workspace)")])
	}
	return seg
}

func isKnownIDEProductSuffix(lastSeg, exeName string) bool {
	low := strings.ToLower(strings.TrimSpace(lastSeg))
	for _, kw := range []string{
		"visual studio code", "vs code", "vscodium", "cursor", "windsurf", "kiro", "antigravity",
		"intellij idea", "goland", "webstorm", "pycharm", "rustrover", "clion", "rider", "phpstorm",
		"microsoft visual studio",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	stem := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(exeName)), ".exe")
	return stem != "" && strings.Contains(low, stem)
}

func stripWinExtendedPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, `\\?\UNC\`) || strings.HasPrefix(s, `\\?\unc\`) {
		return `\\` + s[8:]
	}
	if strings.HasPrefix(s, `\\?\`) {
		return s[4:]
	}
	return s
}

func normalizeWinDirPrefix(dir string) string {
	cleaned := strings.TrimRight(stripWinExtendedPrefix(filepath.Clean(strings.TrimSpace(dir))), "\\/")
	low := strings.ToLower(cleaned)
	if distro := extractWSLDistroFromWinPath(cleaned); distro != "" {
		parts := strings.SplitN(strings.TrimLeft(cleaned, "\\"), "\\", 3)
		if len(parts) == 3 {
			return "\\\\wsl.localhost\\" + strings.ToLower(distro) + "\\" + parts[2]
		}
	}
	return low
}

func isPathInsideDirWin(candidate, normDir string) bool {
	if normDir == "" {
		return false
	}
	c := normalizeWinDirPrefix(candidate)
	if c == normDir {
		return true
	}
	return strings.HasPrefix(c, normDir+`\`)
}
