package sshcore

import (
	"context"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// probeStatsFullScript 零睡眠首次采样脚本：单次 SSH exec 拿回静态系统信息 + 原始 /proc 计数器与网络/GPU 指标
const probeStatsFullScript = `sh -c '
echo "HOST=$(hostname 2>/dev/null || uname -n)"
echo "HOME=$HOME"
echo "KERNEL=$(uname -sr 2>/dev/null)"
echo "CORES=$(nproc 2>/dev/null || grep -c ^processor /proc/cpuinfo 2>/dev/null || echo 1)"
if [ -r /etc/os-release ]; then
  echo "---OSREL---"
  cat /etc/os-release
  echo "---ENDOSREL---"
fi
if [ -r /proc/uptime ]; then
  echo "UPTIME=$(cut -d. -f1 /proc/uptime)"
fi
if [ -r /proc/loadavg ]; then
  echo "LOAD=$(awk "{print \$1,\$2,\$3}" /proc/loadavg)"
fi
if [ -r /proc/stat ]; then
  awk "/^cpu /{printf \"CPURAW=%.0f %.0f\n\", \$2+\$3+\$4+\$5+\$6+\$7+\$8+\$9, \$5+\$6; exit}" /proc/stat
fi
if [ -r /proc/meminfo ]; then
  awk "/^MemTotal:/{t=\$2} /^MemAvailable:/{a=\$2} /^MemFree:/{f=\$2} END{if(a==0)a=f; printf \"MEM=%d %d\n\", t/1024, (t-a)/1024}" /proc/meminfo
fi
if [ -r /proc/net/dev ]; then
  awk "NR>2{gsub(\":\",\" \"); if(\$1!=\"lo\" && \$1!=\"\"){rx+=\$2; tx+=\$10}} END{printf \"NET=%.0f %.0f\n\", rx, tx}" /proc/net/dev
fi
df -Pk / 2>/dev/null | awk "NR==2{printf \"DISK=%s %s %s %s\n\", \$6, \$2, \$3, \$5}"
if command -v nvidia-smi >/dev/null 2>&1; then
  echo "HASGPU=1"
  echo "GPU=$(nvidia-smi --query-gpu=name,utilization.gpu,memory.used,memory.total --format=csv,noheader 2>/dev/null | head -n 1)"
else
  echo "HASGPU=0"
fi
'`

// probeStatsLightScript 高频零睡眠轻量动态采样脚本（跳过静态 OS 信息，适用于每 2-5 秒实时动态条）
const probeStatsLightScript = `sh -c '
if [ -r /proc/uptime ]; then
  echo "UPTIME=$(cut -d. -f1 /proc/uptime)"
fi
if [ -r /proc/loadavg ]; then
  echo "LOAD=$(awk "{print \$1,\$2,\$3}" /proc/loadavg)"
fi
if [ -r /proc/stat ]; then
  awk "/^cpu /{printf \"CPURAW=%.0f %.0f\n\", \$2+\$3+\$4+\$5+\$6+\$7+\$8+\$9, \$5+\$6; exit}" /proc/stat
fi
if [ -r /proc/meminfo ]; then
  awk "/^MemTotal:/{t=\$2} /^MemAvailable:/{a=\$2} /^MemFree:/{f=\$2} END{if(a==0)a=f; printf \"MEM=%d %d\n\", t/1024, (t-a)/1024}" /proc/meminfo
fi
if [ -r /proc/net/dev ]; then
  awk "NR>2{gsub(\":\",\" \"); if(\$1!=\"lo\" && \$1!=\"\"){rx+=\$2; tx+=\$10}} END{printf \"NET=%.0f %.0f\n\", rx, tx}" /proc/net/dev
fi
df -Pk / 2>/dev/null | awk "NR==2{printf \"DISK=%s %s %s %s\n\", \$6, \$2, \$3, \$5}"
'`

// probeStatsLightWithGPUScript 带 GPU 采样的轻量动态脚本（仅在已检出 NVIDIA GPU 的主机上使用）
const probeStatsLightWithGPUScript = `sh -c '
if [ -r /proc/uptime ]; then
  echo "UPTIME=$(cut -d. -f1 /proc/uptime)"
fi
if [ -r /proc/loadavg ]; then
  echo "LOAD=$(awk "{print \$1,\$2,\$3}" /proc/loadavg)"
fi
if [ -r /proc/stat ]; then
  awk "/^cpu /{printf \"CPURAW=%.0f %.0f\n\", \$2+\$3+\$4+\$5+\$6+\$7+\$8+\$9, \$5+\$6; exit}" /proc/stat
fi
if [ -r /proc/meminfo ]; then
  awk "/^MemTotal:/{t=\$2} /^MemAvailable:/{a=\$2} /^MemFree:/{f=\$2} END{if(a==0)a=f; printf \"MEM=%d %d\n\", t/1024, (t-a)/1024}" /proc/meminfo
fi
if [ -r /proc/net/dev ]; then
  awk "NR>2{gsub(\":\",\" \"); if(\$1!=\"lo\" && \$1!=\"\"){rx+=\$2; tx+=\$10}} END{printf \"NET=%.0f %.0f\n\", rx, tx}" /proc/net/dev
fi
df -Pk / 2>/dev/null | awk "NR==2{printf \"DISK=%s %s %s %s\n\", \$6, \$2, \$3, \$5}"
echo "GPU=$(nvidia-smi --query-gpu=name,utilization.gpu,memory.used,memory.total --format=csv,noheader 2>/dev/null | head -n 1)"
'`

// CollectRemoteStats 通过复用的 SSH 连接免 Agent 采集远端主机资源与系统信息
func CollectRemoteStats(ctx context.Context, lease *Lease) (RemoteStats, error) {
	return CollectRemoteStatsWithPrev(ctx, lease, nil)
}

// CollectRemoteStatsWithPrev 使用上一次采样快照做本地零睡眠差分计算（精确得出 CPU% 与实时网卡 Rx/Tx 吞吐）
func CollectRemoteStatsWithPrev(ctx context.Context, lease *Lease, prev *RemoteStats) (RemoteStats, error) {
	stats := RemoteStats{
		SampledAt: time.Now(),
	}
	if lease == nil || lease.IsClosed() {
		return stats, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	stats.HostID = lease.HostID
	stats.LatencyMs = lease.LatencyMs

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sess, err := lease.NewAuxiliarySession(runCtx)
	if err != nil {
		stats.Error = err.Error()
		return stats, err
	}
	defer func() { _ = sess.Close() }()

	script := probeStatsFullScript
	if prev != nil && prev.Hostname != "" && prev.CPUCores > 0 && prev.HasGPU != nil {
		if *prev.HasGPU {
			script = probeStatsLightWithGPUScript
		} else {
			script = probeStatsLightScript
		}
	}

	t0 := time.Now()
	type outRes struct {
		data []byte
		err  error
	}
	ch := make(chan outRes, 1)
	go func() {
		b, cerr := sess.CombinedOutput(script)
		ch <- outRes{b, cerr}
	}()

	var raw []byte
	select {
	case <-runCtx.Done():
		_ = sess.Close()
		stats.Error = i18n.T("t_err_ssh_monitor_timeout")
		return stats, runCtx.Err()
	case r := <-ch:
		raw = r.data
		if r.err != nil && len(raw) == 0 {
			stats.Error = r.err.Error()
			return stats, r.err
		}
	}
	stats.SampledAt = time.Now()
	stats.LatencyMs = time.Since(t0).Milliseconds()
	parseRemoteStatsOutput(&stats, string(raw))
	ApplyStatsDelta(&stats, prev)
	return stats, nil
}

// ApplyStatsDelta 合并静态缓存字段并依据前后两次 /proc 原始计数器本地计算实时 CPU% 与网络 Rx/Tx 速率
func ApplyStatsDelta(cur, prev *RemoteStats) {
	if cur == nil {
		return
	}
	if prev != nil {
		if cur.Hostname == "" {
			cur.Hostname = prev.Hostname
		}
		if cur.OSPretty == "" {
			cur.OSPretty = prev.OSPretty
		}
		if cur.OSFamily == "" {
			cur.OSFamily = prev.OSFamily
		}
		if cur.OSVersion == "" {
			cur.OSVersion = prev.OSVersion
		}
		if cur.HomeDir == "" {
			cur.HomeDir = prev.HomeDir
		}
		if cur.Kernel == "" {
			cur.Kernel = prev.Kernel
		}
		if cur.CPUCores == 0 {
			cur.CPUCores = prev.CPUCores
		}
		if cur.HasGPU == nil && prev.HasGPU != nil {
			v := *prev.HasGPU
			cur.HasGPU = &v
		}
		if cur.CPURawTotal > prev.CPURawTotal && prev.CPURawTotal > 0 {
			dt := cur.CPURawTotal - prev.CPURawTotal
			var di uint64
			if cur.CPURawIdle >= prev.CPURawIdle {
				di = cur.CPURawIdle - prev.CPURawIdle
			}
			if di > dt {
				di = dt
			}
			cur.CPUPercent = float64(dt-di) * 100.0 / float64(dt)
		}
		if !prev.SampledAt.IsZero() && !cur.SampledAt.IsZero() {
			elapsed := cur.SampledAt.Sub(prev.SampledAt).Seconds()
			if elapsed >= 0.2 {
				if cur.NetRawRxBytes >= prev.NetRawRxBytes && prev.NetRawRxBytes > 0 {
					cur.NetRxBPS = int64(float64(cur.NetRawRxBytes-prev.NetRawRxBytes) / elapsed)
				}
				if cur.NetRawTxBytes >= prev.NetRawTxBytes && prev.NetRawTxBytes > 0 {
					cur.NetTxBPS = int64(float64(cur.NetRawTxBytes-prev.NetRawTxBytes) / elapsed)
				}
			}
		}
	}
	// 首次采样尚无前帧 /proc/stat 计数器时，用 Load1/Cores 给出一份瞬时近似值，2 秒后立即切为精确增量
	if cur.CPUPercent == 0 && (prev == nil || prev.CPURawTotal == 0) && cur.CPUCores > 0 && cur.Load1 > 0 {
		est := cur.Load1 * 100.0 / float64(cur.CPUCores)
		if est > 100 {
			est = 100
		}
		cur.CPUPercent = est
	}
}

func parseRemoteStatsOutput(stats *RemoteStats, raw string) {
	var osRelLines []string
	inOSRel := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "---OSREL---" {
			inOSRel = true
			continue
		}
		if line == "---ENDOSREL---" {
			inOSRel = false
			continue
		}
		if inOSRel {
			osRelLines = append(osRelLines, line)
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "HOST":
			stats.Hostname = v
		case "HOME":
			stats.HomeDir = v
		case "KERNEL":
			stats.Kernel = v
		case "CORES":
			stats.CPUCores, _ = strconv.Atoi(v)
		case "UPTIME":
			stats.UptimeSec, _ = strconv.ParseInt(v, 10, 64)
		case "LOAD":
			parts := strings.Fields(v)
			if len(parts) >= 3 {
				stats.Load1, _ = strconv.ParseFloat(parts[0], 64)
				stats.Load5, _ = strconv.ParseFloat(parts[1], 64)
				stats.Load15, _ = strconv.ParseFloat(parts[2], 64)
			}
		case "CPU":
			if tenths, err := strconv.Atoi(v); err == nil {
				stats.CPUPercent = float64(tenths) / 10.0
			}
		case "CPURAW":
			parts := strings.Fields(v)
			if len(parts) >= 2 {
				stats.CPURawTotal, _ = strconv.ParseUint(parts[0], 10, 64)
				stats.CPURawIdle, _ = strconv.ParseUint(parts[1], 10, 64)
			}
		case "NET":
			parts := strings.Fields(v)
			if len(parts) >= 2 {
				stats.NetRawRxBytes, _ = strconv.ParseUint(parts[0], 10, 64)
				stats.NetRawTxBytes, _ = strconv.ParseUint(parts[1], 10, 64)
			}
		case "MEM":
			parts := strings.Fields(v)
			if len(parts) >= 2 {
				stats.MemTotalMB, _ = strconv.ParseInt(parts[0], 10, 64)
				stats.MemUsedMB, _ = strconv.ParseInt(parts[1], 10, 64)
			}
		case "DISK":
			parts := strings.Fields(v)
			if len(parts) >= 4 {
				stats.DiskMount = parts[0]
				totKB, _ := strconv.ParseFloat(parts[1], 64)
				usedKB, _ := strconv.ParseFloat(parts[2], 64)
				stats.DiskTotalGB = totKB / (1024 * 1024)
				stats.DiskUsedGB = usedKB / (1024 * 1024)
				stats.DiskPercent, _ = strconv.Atoi(strings.TrimSuffix(parts[3], "%"))
			}
		case "HASGPU":
			b := v == "1"
			stats.HasGPU = &b
		case "GPU":
			stats.GPUSummary = v
			parseGPUSummary(stats, v)
		}
	}
	if len(osRelLines) > 0 {
		rel := envscan.ParseOSRelease(strings.Join(osRelLines, "\n"))
		stats.OSPretty = rel.PrettyName
		stats.OSFamily, stats.OSVersion = envscan.ResolveOSInfo(envscan.KindSSH, "", stats.HostID, stats.Hostname, rel)
	}
}

func parseGPUSummary(stats *RemoteStats, raw string) {
	if stats == nil || strings.TrimSpace(raw) == "" {
		return
	}
	parts := strings.Split(raw, ",")
	if len(parts) >= 2 {
		u := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[1]), "%"))
		if pct, err := strconv.Atoi(u); err == nil {
			stats.GPUUtilPct = pct
		}
	}
	if len(parts) >= 4 {
		usedFields := strings.Fields(strings.TrimSpace(parts[2]))
		totFields := strings.Fields(strings.TrimSpace(parts[3]))
		if len(usedFields) > 0 {
			stats.GPUMemUsedMB, _ = strconv.Atoi(usedFields[0])
		}
		if len(totFields) > 0 {
			stats.GPUMemTotalMB, _ = strconv.Atoi(totFields[0])
		}
	}
}
