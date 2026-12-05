//go:build windows

package filelock

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

const (
	dirLockMaxSampleFiles   = 64
	dirLockMaxWalkEntries   = 2048
	dirLockMaxWalkDuration  = 1200 * time.Millisecond
	dirLockMaxProcScan      = 512
	dirLockMaxModPerProc    = 128
	dirLockMaxProcScanDur   = 1500 * time.Millisecond
	processBasicInfoClass   = 0
	pebOffsetProcParams64   = 0x20
	procParamsOffsetCWD64   = 0x38
)

var (
	modNtdllDirLock                 = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInformationProcessDL = modNtdllDirLock.NewProc("NtQueryInformationProcess")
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

// FindLockingProcesses 查询正在占用指定文件或目录的进程列表（InspectFileLocks 的显式别名，自动支持文件与目录）
func FindLockingProcesses(targetPath string) ([]LockerProcess, error) {
	return InspectFileLocks(targetPath)
}

// inspectDirLocksWindows 针对目录路径综合使用：
// 1) 抽样目录内最多 64 个文件批量注册至 Windows Restart Manager；
// 2) 有界枚举本机进程，识别工作目录（PEB CWD）、可执行路径或已加载模块位于该目录内的占用进程。
func inspectDirLocksWindows(absDir string) ([]LockerProcess, error) {
	cleanDir := filepath.Clean(absDir)
	seen := make(map[uint32]LockerProcess, 16)

	// 1. 抽样目录内最多 64 个文件批量查询 Restart Manager
	sampleFiles := sampleDirFilesBounded(cleanDir, dirLockMaxSampleFiles, dirLockMaxWalkEntries, dirLockMaxWalkDuration)
	if len(sampleFiles) > 0 {
		rmLockers, err := inspectFilesBatchRM(sampleFiles)
		if err == nil {
			for _, lp := range rmLockers {
				seen[lp.PID] = lp
			}
		}
	}

	// 2. 有界进程快照枚举：检查 ExePath、已加载 DLL/模块路径、以及进程当前工作目录 (CWD)
	procMatches := scanProcessesUsingDirBounded(cleanDir, dirLockMaxProcScan, dirLockMaxProcScanDur)
	for _, lp := range procMatches {
		if _, exists := seen[lp.PID]; !exists {
			seen[lp.PID] = lp
		}
	}

	out := make([]LockerProcess, 0, len(seen))
	for _, lp := range seen {
		out = append(out, lp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Critical != out[j].Critical {
			return !out[i].Critical
		}
		return out[i].PID < out[j].PID
	})
	return out, nil
}

func sampleDirFilesBounded(root string, maxFiles, maxEntries int, maxDur time.Duration) []string {
	files := make([]string, 0, maxFiles)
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
			return nil
		}
		files = append(files, p)
		if len(files) >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	return files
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

func scanProcessesUsingDirBounded(absDir string, maxProcs int, maxDur time.Duration) []LockerProcess {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil
	}

	normDir := normalizeWinDirPrefix(absDir)
	if normDir == "" {
		return nil
	}
	selfPID := uint32(os.Getpid())
	deadline := time.Now().Add(maxDur)
	var matches []LockerProcess
	scanned := 0

	for {
		scanned++
		if scanned > maxProcs || (scanned&0x1F == 0 && time.Now().After(deadline)) {
			break
		}
		pid := pe.ProcessID
		if pid > 4 {
			exeName := windows.UTF16ToString(pe.ExeFile[:])
			exePath := queryProcessImagePath(pid)
			matchedReason := ""

			if exePath != "" && isPathInsideDirWin(exePath, normDir) {
				matchedReason = "module"
			} else if cwd := queryProcessCWD64(pid); cwd != "" && isPathInsideDirWin(cwd, normDir) {
				matchedReason = "cwd"
			} else if hasLoadedModuleInsideDir(pid, normDir, dirLockMaxModPerProc) {
				matchedReason = "module"
			}

			if matchedReason != "" {
				name := exeName
				if name == "" && exePath != "" {
					name = filepath.Base(exePath)
				}
				appType := i18n.T("t_filelock_dir_match_module")
				if matchedReason == "cwd" {
					appType = i18n.T("t_filelock_dir_match_cwd")
				}
				matches = append(matches, LockerProcess{
					PID:       pid,
					StartTime: queryProcessStartTime(pid),
					Name:      name,
					AppName:   name,
					ExePath:   exePath,
					AppType:   appType,
					Critical:  isProtectedSystemProcess(name),
					IsSelf:    pid == selfPID,
				})
			}
		}

		pe.Size = uint32(unsafe.Sizeof(pe))
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return matches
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

// queryProcessCWD64 在 64 位 Windows 上安全只读查询目标进程的 PEB CurrentDirectory（无权限或跨架构时静默返回空）
func queryProcessCWD64(pid uint32) string {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return ""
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
		return ""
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
		return ""
	}

	var dosPath unicodeString64
	if err := windows.ReadProcessMemory(
		h,
		procParamsPtr+procParamsOffsetCWD64,
		(*byte)(unsafe.Pointer(&dosPath)),
		unsafe.Sizeof(dosPath),
		&readBytes,
	); err != nil || dosPath.Buffer == 0 || dosPath.Length == 0 || dosPath.Length > 4096 || dosPath.Length%2 != 0 {
		return ""
	}

	u16Buf := make([]uint16, dosPath.Length/2)
	if err := windows.ReadProcessMemory(
		h,
		dosPath.Buffer,
		(*byte)(unsafe.Pointer(&u16Buf[0])),
		uintptr(dosPath.Length),
		&readBytes,
	); err != nil {
		return ""
	}
	return strings.TrimPrefix(windows.UTF16ToString(u16Buf), `\\?\`)
}

func normalizeWinDirPrefix(dir string) string {
	cleaned := strings.TrimPrefix(filepath.Clean(strings.TrimSpace(dir)), `\\?\`)
	cleaned = strings.ReplaceAll(cleaned, "/", `\`)
	cleaned = strings.TrimRight(cleaned, `\`)
	return strings.ToLower(cleaned)
}

func isPathInsideDirWin(candidate, normDir string) bool {
	if normDir == "" {
		return false
	}
	c := strings.TrimPrefix(filepath.Clean(strings.TrimSpace(candidate)), `\\?\`)
	c = strings.ReplaceAll(c, "/", `\`)
	c = strings.TrimRight(c, `\`)
	c = strings.ToLower(c)
	if c == normDir {
		return true
	}
	return strings.HasPrefix(c, normDir+`\`)
}
