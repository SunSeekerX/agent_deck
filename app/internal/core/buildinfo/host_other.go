//go:build !windows

package buildinfo

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

func probeStaticHostInfo() HostInfo {
	osName := runtime.GOOS
	if osName != "" {
		osName = strings.ToUpper(osName[:1]) + osName[1:]
	}
	return HostInfo{
		OSName:   osName,
		CPUCores: runtime.NumCPU(),
	}
}

func probeHostMemory() (uint64, uint64) {
	if runtime.GOOS != "linux" {
		return 0, 0
	}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	var total, avail uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "MemTotal:") {
			total = parseProcMemKB(line)
		} else if strings.HasPrefix(line, "MemAvailable:") {
			avail = parseProcMemKB(line)
		}
		if total > 0 && avail > 0 {
			break
		}
	}
	return total, avail
}

func parseProcMemKB(line string) uint64 {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	kb, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return kb * 1024
}
