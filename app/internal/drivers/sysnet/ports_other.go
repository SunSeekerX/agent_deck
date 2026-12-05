//go:build !windows

package sysnet

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agent_deck/internal/kit/i18n"
)

// ScanListeningPorts 扫描类 Unix 平台本机监听端口（优先 ss -tulpnH）
func ScanListeningPorts(ctx context.Context, _ bool) ([]ListeningPort, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if ssPath, err := exec.LookPath("ss"); err == nil {
		cmd := exec.CommandContext(cctx, ssPath, "-tulpnH")
		var out bytes.Buffer
		cmd.Stdout = &out
		if rerr := cmd.Run(); rerr == nil || out.Len() > 0 {
			return parseSSOutputWithEnv(out.String(), runtime.GOOS, ""), nil
		}
	}
	return nil, nil
}

// KillProcessSafe 安全终止指定 PID，内置系统关键进程与当前进程保护
func KillProcessSafe(pid int) error {
	if pid <= 4 || pid == os.Getpid() {
		return i18n.NewError("t_sysnet_err_kill_protected", "Refusing to terminate protected system or AgentDeck process (PID {pid})", i18n.Args{"pid": pid}, nil)
	}
	name := ""
	if raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm"); err == nil {
		name = strings.TrimSpace(string(raw))
	}
	if IsProtectedProcess(pid, name) {
		return i18n.NewError("t_sysnet_err_kill_protected_name", "Refusing to terminate protected system process {name} (PID {pid})", i18n.Args{"name": name, "pid": pid}, nil)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return i18n.NewError("t_sysnet_err_kill_failed", "Failed to terminate process PID {pid}", i18n.Args{"pid": pid}, err)
	}
	return nil
}

// KillPortProcessSafe 安全终止目标监听端口对应进程
func KillPortProcessSafe(_ context.Context, port ListeningPort) error {
	if port.Protected || IsProtectedProcess(port.PID, port.ProcessName) {
		return i18n.NewError("t_sysnet_err_kill_protected_name", "Refusing to terminate protected system process {name} (PID {pid})", i18n.Args{"name": firstNonEmptyStr(port.ProcessName, "system"), "pid": port.PID}, nil)
	}
	return KillProcessSafe(port.PID)
}

// SnapshotDevProcesses 采集本机内存、可选 GPU 与高占用开发进程概览（Linux/macOS 回退实现）
func SnapshotDevProcesses(ctx context.Context) (LocalPerfSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snap := LocalPerfSnapshot{
		CapturedAt: time.Now(),
		CPUCores:   runtime.NumCPU(),
	}

	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		var totalKB, availKB float64
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			val, _ := strconv.ParseFloat(fields[1], 64)
			switch fields[0] {
			case "MemTotal:":
				totalKB = val
			case "MemAvailable:":
				availKB = val
			}
		}
		if totalKB > 0 {
			snap.MemTotalMB = totalKB / 1024.0
			snap.MemUsedMB = (totalKB - availKB) / 1024.0
			if snap.MemUsedMB < 0 {
				snap.MemUsedMB = 0
			}
			snap.MemPercent = (snap.MemUsedMB / snap.MemTotalMB) * 100.0
		}
	}

	if exe, err := exec.LookPath("nvidia-smi"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		cmd := exec.CommandContext(cctx, exe,
			"--query-gpu=name,memory.used,memory.total,utilization.gpu,temperature.gpu",
			"--format=csv,noheader,nounits",
		)
		var out bytes.Buffer
		cmd.Stdout = &out
		if cmd.Run() == nil {
			snap.GPU = ParseNvidiaSMIOutput(out.String())
		}
		cancel()
	}

	if entries, err := os.ReadDir("/proc"); err == nil {
		buckets := map[string]*DevProcessStat{}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			pid, perr := strconv.Atoi(e.Name())
			if perr != nil || pid <= 0 {
				continue
			}
			snap.TotalProcesses++
			commRaw, cerr := os.ReadFile("/proc/" + e.Name() + "/comm")
			if cerr != nil {
				continue
			}
			cat, disp, ok := ClassifyDevProcess(string(commRaw))
			if !ok {
				continue
			}
			var rssMB float64
			if stRaw, serr := os.ReadFile("/proc/" + e.Name() + "/status"); serr == nil {
				for _, line := range strings.Split(string(stRaw), "\n") {
					if strings.HasPrefix(line, "VmRSS:") {
						f := strings.Fields(line)
						if len(f) >= 2 {
							kb, _ := strconv.ParseFloat(f[1], 64)
							rssMB = kb / 1024.0
						}
						break
					}
				}
			}
			b := buckets[cat]
			if b == nil {
				b = &DevProcessStat{Category: cat, Name: disp, TopPID: pid}
				buckets[cat] = b
			}
			b.Count++
			b.MemoryMB += rssMB
		}
		for _, b := range buckets {
			snap.DevProcesses = append(snap.DevProcesses, *b)
		}
		sort.Slice(snap.DevProcesses, func(i, j int) bool {
			return snap.DevProcesses[i].MemoryMB > snap.DevProcesses[j].MemoryMB
		})
	}
	return snap, nil
}
