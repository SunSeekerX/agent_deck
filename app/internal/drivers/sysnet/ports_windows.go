//go:build windows

package sysnet

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	modKernel32SysNet      = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatus = modKernel32SysNet.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes     = modKernel32SysNet.NewProc("GetSystemTimes")

	modPsapiSysNet           = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo = modPsapiSysNet.NewProc("GetProcessMemoryInfo")

	procGetExtendedUdpTable = modIphlpapiSysNet.NewProc("GetExtendedUdpTable")
)

const (
	tcpTableOwnerPIDListenerWin uintptr = 3
	udpTableOwnerPIDWin         uintptr = 1
)

type memoryStatusEx struct {
	dwLength                uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

var (
	cpuSampleMu   sync.Mutex
	cpuLastIdle   uint64
	cpuLastKernel uint64
	cpuLastUser   uint64
	cpuLastAt     time.Time
)

// ScanListeningPorts 扫描 Windows 本机监听端口（原生 Win32 GetExtendedTcpTable/GetExtendedUdpTable + 进程路径），
// 可选并发探测当前已在运行中的 WSL 发行版 ss -tulpn（绝不唤醒休眠/已停止的 WSL VM）
func ScanListeningPorts(ctx context.Context, includeWSL bool) ([]ListeningPort, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	procNames := snapshotProcessNameMap()

	var (
		wg       sync.WaitGroup
		winPorts []ListeningPort
		winErr   error
		wslPorts []ListeningPort
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		winPorts, winErr = scanWindowsListeningPortsWithProcs(ctx, procNames)
	}()

	if includeWSL && (hasRunningWSLVMProcess(procNames) || hasRegisteredWSL1Distro()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			running := listRunningWSLDistrosWin(ctx)
			if distro := selectRunningWSLDistro(running, defaultRegisteredWSLDistro()); distro != "" {
				wslPorts = scanWSLListeningPorts(ctx, distro)
			}
		}()
	}

	wg.Wait()
	if winErr != nil && len(wslPorts) == 0 {
		return nil, winErr
	}

	merged := make([]ListeningPort, 0, len(winPorts)+len(wslPorts))
	merged = append(merged, winPorts...)
	merged = append(merged, wslPorts...)
	SortListeningPorts(merged)
	return merged, nil
}

func scanWindowsListeningPorts(parent context.Context) ([]ListeningPort, error) {
	return scanWindowsListeningPortsWithProcs(parent, nil)
}

func scanWindowsListeningPortsWithProcs(parent context.Context, procNames map[uint32]string) ([]ListeningPort, error) {
	if parent != nil && parent.Err() != nil {
		return nil, parent.Err()
	}

	ports, err := scanWindowsListeningPortsWin32()
	if err != nil {
		ports, err = scanWindowsListeningPortsNetstat(parent)
		if err != nil {
			return nil, err
		}
	}

	if procNames == nil {
		procNames = snapshotProcessNameMap()
	}
	pathCache := make(map[uint32]string, len(ports))

	for i := range ports {
		pid := uint32(ports[i].PID)
		name := procNames[pid]
		exePath, cached := pathCache[pid]
		if !cached {
			exePath = queryProcessImagePathWin(pid)
			pathCache[pid] = exePath
		}
		if name == "" && exePath != "" {
			name = baseExeName(exePath)
		}
		if name == "" && pid == 4 {
			name = "System"
		}
		ports[i].ProcessName = name
		ports[i].ExePath = exePath
		ports[i].Protected = IsProtectedProcess(ports[i].PID, name)
	}
	return ports, nil
}

func queryExtendedNetTableBuffer(proc *windows.LazyProc, family, tableClass uintptr) ([]byte, error) {
	if proc == nil {
		return nil, fmt.Errorf("nil iphlpapi proc")
	}
	if err := proc.Find(); err != nil {
		return nil, err
	}
	var size uint32
	for attempt := 0; attempt < 4; attempt++ {
		var bufPtr uintptr
		var buf []byte
		if size > 0 {
			buf = make([]byte, size)
			bufPtr = uintptr(unsafe.Pointer(&buf[0]))
		}
		ret, _, _ := proc.Call(
			bufPtr,
			uintptr(unsafe.Pointer(&size)),
			0, // bOrder = FALSE
			family,
			tableClass,
			0,
		)
		if ret == 0 {
			return buf, nil
		}
		if ret == errInsufficientBufferWin {
			size += 4096
			continue
		}
		return nil, fmt.Errorf("iphlpapi table query(family=%d,class=%d) failed with code %d", family, tableClass, ret)
	}
	return nil, fmt.Errorf("iphlpapi table query(family=%d,class=%d) buffer retry exhausted", family, tableClass)
}

func scanWindowsListeningPortsWin32() ([]ListeningPort, error) {
	var (
		tcp4Ports, tcp6Ports, udp4Ports, udp6Ports []ListeningPort
		successCount                               int
		firstErr                                   error
	)

	if buf, err := queryExtendedNetTableBuffer(procGetExtendedTcpTable, afInetWin, tcpTableOwnerPIDListenerWin); err == nil {
		tcp4Ports = parseWinTCP4ListenerTable(buf)
		successCount++
	} else if firstErr == nil {
		firstErr = err
	}

	if buf, err := queryExtendedNetTableBuffer(procGetExtendedTcpTable, afInet6Win, tcpTableOwnerPIDListenerWin); err == nil {
		tcp6Ports = parseWinTCP6ListenerTable(buf)
		successCount++
	} else if firstErr == nil {
		firstErr = err
	}

	if buf, err := queryExtendedNetTableBuffer(procGetExtendedUdpTable, afInetWin, udpTableOwnerPIDWin); err == nil {
		udp4Ports = parseWinUDP4OwnerTable(buf)
		successCount++
	} else if firstErr == nil {
		firstErr = err
	}

	if buf, err := queryExtendedNetTableBuffer(procGetExtendedUdpTable, afInet6Win, udpTableOwnerPIDWin); err == nil {
		udp6Ports = parseWinUDP6OwnerTable(buf)
		successCount++
	} else if firstErr == nil {
		firstErr = err
	}

	if successCount == 0 {
		return nil, firstErr
	}
	return mergeWinListeningPorts(tcp4Ports, tcp6Ports, udp4Ports, udp6Ports), nil
}

func scanWindowsListeningPortsNetstat(parent context.Context) ([]ListeningPort, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "netstat", "-ano")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return nil, i18n.NewError("t_sysnet_err_netstat_failed", "Failed to query Windows listening ports via netstat", nil, err)
	}
	return ParseWindowsNetstatOutput(out.String()), nil
}

func listRunningWSLDistrosWin(parent context.Context) []string {
	wslExe, err := exec.LookPath("wsl.exe")
	if err != nil {
		return nil
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(ctx, wslExe, "--list", "--quiet", "--running")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return nil
	}
	return parseWSLRunningDistroNames(out.Bytes())
}

func hasRegisteredWSL1Distro() bool {
	root, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return false
	}
	defer root.Close()

	subkeys, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return false
	}
	for _, sk := range subkeys {
		k, oerr := winreg.OpenKey(root, sk, winreg.QUERY_VALUE)
		if oerr != nil {
			continue
		}
		name, _, nerr := k.GetStringValue("DistributionName")
		ver, _, verr := k.GetIntegerValue("Version")
		flags, _, ferr := k.GetIntegerValue("Flags")
		_ = k.Close()
		name = strings.TrimSpace(name)
		if nerr != nil || name == "" || strings.HasPrefix(strings.ToLower(name), "docker-desktop") {
			continue
		}
		if verr == nil && ver == 1 {
			return true
		}
		if verr != nil && ferr == nil && (flags&0x8) == 0 {
			return true
		}
	}
	return false
}

func scanWSLListeningPorts(parent context.Context, distro string) []ListeningPort {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()

	args := []string{}
	if strings.TrimSpace(distro) != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--", "sh", "-c", "ss -tulpnH 2>/dev/null || ss -tulpn 2>/dev/null")
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return nil
	}
	return ParseWSLSSOutput(out.String(), distro)
}

func defaultRegisteredWSLDistro() string {
	root, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, winreg.QUERY_VALUE|winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	defer root.Close()

	if defGUID, _, gerr := root.GetStringValue("DefaultDistribution"); gerr == nil && strings.TrimSpace(defGUID) != "" {
		if dk, oerr := winreg.OpenKey(root, strings.TrimSpace(defGUID), winreg.QUERY_VALUE); oerr == nil {
			name, _, nerr := dk.GetStringValue("DistributionName")
			_ = dk.Close()
			name = strings.TrimSpace(name)
			if nerr == nil && name != "" && !strings.HasPrefix(strings.ToLower(name), "docker-desktop") {
				return name
			}
		}
	}

	subkeys, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return ""
	}
	for _, sk := range subkeys {
		k, oerr := winreg.OpenKey(root, sk, winreg.QUERY_VALUE)
		if oerr != nil {
			continue
		}
		name, _, nerr := k.GetStringValue("DistributionName")
		_ = k.Close()
		name = strings.TrimSpace(name)
		if nerr == nil && name != "" && !strings.HasPrefix(strings.ToLower(name), "docker-desktop") {
			return name
		}
	}
	return ""
}

func snapshotProcessNameMap() map[uint32]string {
	out := map[uint32]string{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return out
	}
	for {
		out[entry.ProcessID] = windows.UTF16ToString(entry.ExeFile[:])
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out
}

func queryProcessImagePathWin(pid uint32) string {
	if pid <= 4 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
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

func queryProcessWorkingSetMB(pid uint32) float64 {
	if pid <= 4 {
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)

	var pmc processMemoryCounters
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	r, _, _ := procGetProcessMemoryInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&pmc)),
		uintptr(pmc.cb),
	)
	if r == 0 {
		return 0
	}
	return float64(pmc.workingSetSize) / (1024.0 * 1024.0)
}

// KillProcessSafe 安全终止指定 Windows PID，内置系统关键进程与自身进程保护名单严禁误杀
func KillProcessSafe(pid int) error {
	if pid <= 4 || pid == os.Getpid() {
		return i18n.NewError("t_sysnet_err_kill_protected", "Refusing to terminate protected system or AgentDeck process (PID {pid})", i18n.Args{"pid": pid}, nil)
	}
	names := snapshotProcessNameMap()
	name := names[uint32(pid)]
	if name == "" {
		name = baseExeName(queryProcessImagePathWin(uint32(pid)))
	}
	if IsProtectedProcess(pid, name) {
		return i18n.NewError("t_sysnet_err_kill_protected_name", "Refusing to terminate protected system process {name} (PID {pid})", i18n.Args{"name": name, "pid": pid}, nil)
	}

	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return i18n.NewError("t_sysnet_err_kill_open_failed", "Failed to open process PID {pid} (administrator privileges may be required)", i18n.Args{"pid": pid}, err)
	}
	defer windows.CloseHandle(h)

	if err := windows.TerminateProcess(h, 1); err != nil {
		return i18n.NewError("t_sysnet_err_kill_failed", "Failed to terminate process PID {pid}", i18n.Args{"pid": pid}, err)
	}
	_, _ = windows.WaitForSingleObject(h, 2500)
	return nil
}

// KillPortProcessSafe 按端口环境安全终止 Windows 本机或 WSL 内的目标进程
func KillPortProcessSafe(ctx context.Context, port ListeningPort) error {
	if port.Protected || IsProtectedProcess(port.PID, port.ProcessName) {
		return i18n.NewError("t_sysnet_err_kill_protected_name", "Refusing to terminate protected system process {name} (PID {pid})", i18n.Args{"name": firstNonEmptyStr(port.ProcessName, "system"), "pid": port.PID}, nil)
	}
	if port.Env == "wsl" {
		return killWSLProcessSafe(ctx, port.Distro, port.PID, port.ProcessName)
	}
	return KillProcessSafe(port.PID)
}

func killWSLProcessSafe(parent context.Context, distro string, pid int, name string) error {
	if pid <= 1 || IsProtectedProcess(pid, name) {
		return i18n.NewError("t_sysnet_err_kill_protected", "Refusing to terminate protected system or AgentDeck process (PID {pid})", i18n.Args{"pid": pid}, nil)
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()

	args := []string{}
	if strings.TrimSpace(distro) != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--", "kill", "-9", strconv.Itoa(pid))
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return i18n.NewError("t_sysnet_err_kill_wsl_failed", "Failed to terminate WSL process PID {pid}", i18n.Args{"pid": pid}, fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String())))
	}
	return nil
}

// SnapshotDevProcesses 采集本机内存、CPU 概览、可选 NVIDIA 显存与高占用开发进程聚合统计
func SnapshotDevProcesses(ctx context.Context) (LocalPerfSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snap := LocalPerfSnapshot{
		CapturedAt: time.Now(),
		CPUCores:   runtime.NumCPU(),
	}

	// 1. 本机物理内存使用率（零子进程）
	var mem memoryStatusEx
	mem.dwLength = uint32(unsafe.Sizeof(mem))
	if r, _, _ := procGlobalMemoryStatus.Call(uintptr(unsafe.Pointer(&mem))); r != 0 && mem.ullTotalPhys > 0 {
		totalMB := float64(mem.ullTotalPhys) / (1024.0 * 1024.0)
		availMB := float64(mem.ullAvailPhys) / (1024.0 * 1024.0)
		usedMB := totalMB - availMB
		if usedMB < 0 {
			usedMB = 0
		}
		snap.MemTotalMB = totalMB
		snap.MemUsedMB = usedMB
		snap.MemPercent = (usedMB / totalMB) * 100.0
	}

	// 2. 并发采集 CPU 使用率、可选 NVIDIA 显存与高占用开发进程聚合
	var (
		wg       sync.WaitGroup
		cpuPct   float64
		gpuSnap  GPUSnapshot
		devStats []DevProcessStat
		totProcs int
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		cpuPct = sampleWindowsCPUPercent(ctx)
	}()
	go func() {
		defer wg.Done()
		gpuSnap = probeNvidiaGPUWin(ctx)
	}()
	go func() {
		defer wg.Done()
		devStats, totProcs = aggregateWindowsDevProcesses()
	}()
	wg.Wait()

	snap.CPUPercent = cpuPct
	snap.GPU = gpuSnap
	snap.DevProcesses = devStats
	snap.TotalProcesses = totProcs
	return snap, nil
}

func readSystemTimes64() (idle, kernel, user uint64, ok bool) {
	var ftIdle, ftKernel, ftUser windows.Filetime
	r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&ftIdle)),
		uintptr(unsafe.Pointer(&ftKernel)),
		uintptr(unsafe.Pointer(&ftUser)),
	)
	if r == 0 {
		return 0, 0, 0, false
	}
	to64 := func(ft windows.Filetime) uint64 {
		return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
	}
	return to64(ftIdle), to64(ftKernel), to64(ftUser), true
}

func sampleWindowsCPUPercent(ctx context.Context) float64 {
	i1, k1, u1, ok := readSystemTimes64()
	if !ok {
		return 0
	}

	cpuSampleMu.Lock()
	havePrev := !cpuLastAt.IsZero() && time.Since(cpuLastAt) >= 200*time.Millisecond && time.Since(cpuLastAt) <= 30*time.Second
	prevI, prevK, prevU := cpuLastIdle, cpuLastKernel, cpuLastUser
	if havePrev {
		cpuLastIdle, cpuLastKernel, cpuLastUser, cpuLastAt = i1, k1, u1, time.Now()
	}
	cpuSampleMu.Unlock()

	if havePrev {
		return computeCPUPct(prevI, prevK, prevU, i1, k1, u1)
	}

	select {
	case <-ctx.Done():
		return 0
	case <-time.After(140 * time.Millisecond):
	}
	i2, k2, u2, ok2 := readSystemTimes64()
	if !ok2 {
		return 0
	}
	cpuSampleMu.Lock()
	cpuLastIdle, cpuLastKernel, cpuLastUser, cpuLastAt = i2, k2, u2, time.Now()
	cpuSampleMu.Unlock()
	return computeCPUPct(i1, k1, u1, i2, k2, u2)
}

func computeCPUPct(i1, k1, u1, i2, k2, u2 uint64) float64 {
	if k2 < k1 || u2 < u1 || i2 < i1 {
		return 0
	}
	dIdle := i2 - i1
	dTotal := (k2 - k1) + (u2 - u1)
	if dTotal == 0 || dIdle > dTotal {
		return 0
	}
	pct := float64(dTotal-dIdle) / float64(dTotal) * 100.0
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func aggregateWindowsDevProcesses() ([]DevProcessStat, int) {
	procMap := snapshotProcessNameMap()
	total := len(procMap)

	type agg struct {
		stat   DevProcessStat
		topMem float64
	}
	buckets := map[string]*agg{}

	for pid, name := range procMap {
		cat, disp, ok := ClassifyDevProcess(name)
		if !ok {
			continue
		}
		memMB := queryProcessWorkingSetMB(pid)
		b := buckets[cat]
		if b == nil {
			b = &agg{
				stat: DevProcessStat{
					Category: cat,
					Name:     disp,
					TopPID:   int(pid),
				},
				topMem: -1,
			}
			buckets[cat] = b
		}
		b.stat.Count++
		b.stat.MemoryMB += memMB
		if memMB > b.topMem {
			b.topMem = memMB
			b.stat.TopPID = int(pid)
			if p := queryProcessImagePathWin(pid); p != "" {
				b.stat.SamplePath = p
			}
		}
	}

	out := make([]DevProcessStat, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, b.stat)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MemoryMB != out[j].MemoryMB {
			return out[i].MemoryMB > out[j].MemoryMB
		}
		return out[i].Count > out[j].Count
	})
	return out, total
}
