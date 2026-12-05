package sshcore

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
)

// RemoteProcess 表示远端主机按 CPU 排序的活跃进程条目
type RemoteProcess struct {
	PID     int     `json:"pid"`
	User    string  `json:"user"`
	CPUPct  float64 `json:"cpuPct"`
	MemPct  float64 `json:"memPct"`
	RSSMB   float64 `json:"rssMb"`
	Command string  `json:"command"`
}

// RemoteListeningPort 表示远端主机监听端口（支持一键创建本地 -L 转发隧道）
type RemoteListeningPort struct {
	Proto       string `json:"proto"` // tcp | tcp6 | udp
	BindAddr    string `json:"bindAddr"`
	Port        int    `json:"port"`
	ProcessName string `json:"processName"`
	PID         int    `json:"pid"`
}

// RemoteDockerContainer 表示远端 Docker 容器状态
type RemoteDockerContainer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"` // running | exited | paused | restarting
	Status string `json:"status"`
	Ports  string `json:"ports"`
}

// RemoteDiskMount 表示远端单块挂载点容量详情
type RemoteDiskMount struct {
	Filesystem string  `json:"filesystem"`
	Mount      string  `json:"mount"`
	TotalGB    float64 `json:"totalGb"`
	UsedGB     float64 `json:"usedGb"`
	UsedPct    int     `json:"usedPct"`
}

// RemoteGPUDevice 表示远端单张 NVIDIA GPU 实时指标
type RemoteGPUDevice struct {
	Index      int    `json:"index"`
	Name       string `json:"name"`
	UtilPct    int    `json:"utilPct"`
	MemUsedMB  int    `json:"memUsedMb"`
	MemTotalMB int    `json:"memTotalMb"`
	TempC      int    `json:"tempC"`
}

// RemoteSystemdUnit 表示远端 systemd 服务单元运行状态
type RemoteSystemdUnit struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

// RemoteCronJob 表示远端计划任务条目（用户 crontab 或 /etc/cron.d）
type RemoteCronJob struct {
	Schedule string `json:"schedule"`
	Command  string `json:"command"`
	Source   string `json:"source"`
}

// RemoteInspectSnapshot 汇总底部动态监控栏深度下钻的全部运维信息（单次 SSH exec 采集）
type RemoteInspectSnapshot struct {
	HostID     string                  `json:"hostId"`
	SampledAt  time.Time               `json:"sampledAt"`
	Processes  []RemoteProcess         `json:"processes"`
	Ports      []RemoteListeningPort   `json:"ports"`
	Containers []RemoteDockerContainer `json:"containers"`
	Disks      []RemoteDiskMount       `json:"disks"`
	GPUs       []RemoteGPUDevice       `json:"gpus"`
	Services   []RemoteSystemdUnit     `json:"services"`
	CronJobs   []RemoteCronJob         `json:"cronJobs"`
	HasDocker  bool                    `json:"hasDocker"`
	HasSystemd bool                    `json:"hasSystemd"`
	Error      string                  `json:"error,omitempty"`
}

const probeInspectScript = `sh -c '
echo "---PROCS---"
(ps -eo pid=,user=,pcpu=,pmem=,rss=,args= --sort=-pcpu 2>/dev/null || ps -eo pid=,user=,pcpu=,pmem=,rss=,args= 2>/dev/null) | head -n 18
echo "---PORTS---"
if command -v ss >/dev/null 2>&1; then
  ss -tlnpH 2>/dev/null || ss -tlnp 2>/dev/null | tail -n +2
elif command -v netstat >/dev/null 2>&1; then
  netstat -tlnp 2>/dev/null | tail -n +3
fi
echo "---DOCKER---"
if command -v docker >/dev/null 2>&1; then
  echo "__DOCKER_OK__"
  docker ps -a --format "{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}" 2>/dev/null | head -n 30
fi
echo "---DISKS---"
df -Pk 2>/dev/null | awk "NR>1 && \$1 !~ /^(tmpfs|devtmpfs|udev|overlay|squashfs|none|efivarfs)$/ && \$2+0 > 0 {printf \"%s|%s|%s|%s|%s\n\", \$1, \$6, \$2, \$3, \$5}"
echo "---GPUS---"
if command -v nvidia-smi >/dev/null 2>&1; then
  nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu --format=csv,noheader,nounits 2>/dev/null
fi
echo "---SYSTEMD---"
if command -v systemctl >/dev/null 2>&1; then
  echo "__SYSTEMD_OK__"
  systemctl list-units --type=service --no-pager --no-legend --plain 2>/dev/null | head -n 35
fi
echo "---CRON---"
if command -v crontab >/dev/null 2>&1; then
  echo "__CRON_SRC__|crontab"
  crontab -l 2>/dev/null | head -n 40
fi
if [ -d /etc/cron.d ]; then
  for f in /etc/cron.d/*; do
    [ -r "$f" ] && [ -f "$f" ] || continue
    echo "__CRON_SRC__|$f"
    head -n 20 "$f" 2>/dev/null
  done
fi
'`

// runAuxCommandWithContext 在辅助 SSH 会话上执行单次命令，并严格受 ctx 取消/超时约束（取消时立即关闭会话通道防止阻塞）
func runAuxCommandWithContext(ctx context.Context, lease *Lease, cmd string, stdin io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { go func() { _ = sess.Close() }() }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if stdin != nil {
		sess.Stdin = stdin
	}
	type outRes struct {
		data []byte
		err  error
	}
	ch := make(chan outRes, 1)
	go func() {
		b, cerr := sess.CombinedOutput(cmd)
		ch <- outRes{b, cerr}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return r.data, r.err
	}
}

// CollectRemoteInspect 免 Agent 单次采集远端 Top 进程、监听端口、Docker 容器、多盘与多卡 GPU
func CollectRemoteInspect(ctx context.Context, lease *Lease) (RemoteInspectSnapshot, error) {
	snap := RemoteInspectSnapshot{SampledAt: time.Now()}
	if lease == nil || lease.IsClosed() {
		return snap, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	snap.HostID = lease.HostID
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	data, err := runAuxCommandWithContext(runCtx, lease, probeInspectScript, nil)
	if err != nil && len(data) == 0 {
		if runCtx.Err() != nil {
			snap.Error = i18n.T("t_err_ssh_monitor_timeout")
			return snap, runCtx.Err()
		}
		snap.Error = err.Error()
		return snap, err
	}
	ParseRemoteInspectOutput(&snap, string(data))
	return snap, nil
}

// ParseRemoteInspectOutput 解析单次运维下钻脚本输出
func ParseRemoteInspectOutput(snap *RemoteInspectSnapshot, raw string) {
	if snap == nil {
		return
	}
	section := ""
	cronSource := "crontab"
	seenPort := map[string]bool{}

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		switch line {
		case "---PROCS---":
			section = "procs"
			continue
		case "---PORTS---":
			section = "ports"
			continue
		case "---DOCKER---":
			section = "docker"
			continue
		case "---DISKS---":
			section = "disks"
			continue
		case "---GPUS---":
			section = "gpus"
			continue
		case "---SYSTEMD---":
			section = "systemd"
			continue
		case "---CRON---":
			section = "cron"
			cronSource = "crontab"
			continue
		}

		switch section {
		case "procs":
			fields := strings.Fields(line)
			if len(fields) < 6 {
				continue
			}
			pid, perr := strconv.Atoi(fields[0])
			if perr != nil || pid <= 0 {
				continue
			}
			cpuPct, _ := strconv.ParseFloat(fields[2], 64)
			memPct, _ := strconv.ParseFloat(fields[3], 64)
			rssKB, _ := strconv.ParseFloat(fields[4], 64)
			cmd := strings.Join(fields[5:], " ")
			snap.Processes = append(snap.Processes, RemoteProcess{
				PID:     pid,
				User:    fields[1],
				CPUPct:  cpuPct,
				MemPct:  memPct,
				RSSMB:   rssKB / 1024.0,
				Command: cmd,
			})

		case "ports":
			if lp, ok := parseListeningPortLine(line); ok {
				key := fmt.Sprintf("%s:%d", lp.BindAddr, lp.Port)
				if !seenPort[key] {
					seenPort[key] = true
					snap.Ports = append(snap.Ports, lp)
				}
			}

		case "docker":
			if line == "__DOCKER_OK__" {
				snap.HasDocker = true
				continue
			}
			parts := strings.SplitN(line, "|", 6)
			if len(parts) < 5 {
				continue
			}
			ports := ""
			if len(parts) >= 6 {
				ports = strings.TrimSpace(parts[5])
			}
			snap.Containers = append(snap.Containers, RemoteDockerContainer{
				ID:     strings.TrimSpace(parts[0]),
				Name:   strings.TrimSpace(parts[1]),
				Image:  strings.TrimSpace(parts[2]),
				State:  strings.ToLower(strings.TrimSpace(parts[3])),
				Status: strings.TrimSpace(parts[4]),
				Ports:  ports,
			})

		case "disks":
			parts := strings.Split(line, "|")
			if len(parts) < 5 {
				continue
			}
			totKB, _ := strconv.ParseFloat(parts[2], 64)
			usedKB, _ := strconv.ParseFloat(parts[3], 64)
			pct, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(parts[4]), "%"))
			snap.Disks = append(snap.Disks, RemoteDiskMount{
				Filesystem: strings.TrimSpace(parts[0]),
				Mount:      strings.TrimSpace(parts[1]),
				TotalGB:    totKB / (1024 * 1024),
				UsedGB:     usedKB / (1024 * 1024),
				UsedPct:    pct,
			})

		case "gpus":
			parts := strings.Split(line, ",")
			if len(parts) < 5 {
				continue
			}
			idx, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
			util, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
			mUsed, _ := strconv.Atoi(strings.TrimSpace(parts[3]))
			mTot, _ := strconv.Atoi(strings.TrimSpace(parts[4]))
			temp := 0
			if len(parts) >= 6 {
				temp, _ = strconv.Atoi(strings.TrimSpace(parts[5]))
			}
			snap.GPUs = append(snap.GPUs, RemoteGPUDevice{
				Index:      idx,
				Name:       strings.TrimSpace(parts[1]),
				UtilPct:    util,
				MemUsedMB:  mUsed,
				MemTotalMB: mTot,
				TempC:      temp,
			})

		case "systemd":
			if line == "__SYSTEMD_OK__" {
				snap.HasSystemd = true
				continue
			}
			if unit, ok := parseSystemdUnitLine(line); ok {
				snap.HasSystemd = true
				if len(snap.Services) < 35 {
					snap.Services = append(snap.Services, unit)
				}
			}

		case "cron":
			if strings.HasPrefix(line, "__CRON_SRC__|") {
				src := strings.TrimSpace(strings.TrimPrefix(line, "__CRON_SRC__|"))
				if src != "" {
					cronSource = src
				}
				continue
			}
			if len(snap.CronJobs) >= 50 {
				continue
			}
			if job, ok := parseCronJobLine(line, cronSource); ok {
				snap.CronJobs = append(snap.CronJobs, job)
			}
		}
	}
}

func parseSystemdUnitLine(line string) (RemoteSystemdUnit, bool) {
	fields := strings.Fields(line)
	if len(fields) > 0 && (fields[0] == "●" || fields[0] == "*") {
		fields = fields[1:]
	}
	if len(fields) < 4 {
		return RemoteSystemdUnit{}, false
	}
	desc := ""
	if len(fields) >= 5 {
		desc = strings.Join(fields[4:], " ")
	}
	return RemoteSystemdUnit{
		Unit:        fields[0],
		Load:        fields[1],
		Active:      fields[2],
		Sub:         fields[3],
		Description: desc,
	}, true
}

func parseCronJobLine(line, source string) (RemoteCronJob, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return RemoteCronJob{}, false
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return RemoteCronJob{}, false
	}
	// 跳过 SHELL=... / PATH=... / MAILTO=... 等环境变量赋值行
	if !strings.HasPrefix(fields[0], "@") && strings.Contains(fields[0], "=") {
		return RemoteCronJob{}, false
	}
	isSystemCron := strings.HasPrefix(source, "/etc/cron.d/")

	if strings.HasPrefix(fields[0], "@") {
		switch strings.ToLower(fields[0]) {
		case "@reboot", "@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly":
		default:
			return RemoteCronJob{}, false
		}
		if isSystemCron {
			if len(fields) < 3 {
				return RemoteCronJob{}, false
			}
			return RemoteCronJob{
				Schedule: fields[0],
				Command:  strings.Join(fields[2:], " "),
				Source:   source,
			}, true
		}
		return RemoteCronJob{
			Schedule: fields[0],
			Command:  strings.Join(fields[1:], " "),
			Source:   source,
		}, true
	}

	if isSystemCron {
		if len(fields) < 7 {
			return RemoteCronJob{}, false
		}
		return RemoteCronJob{
			Schedule: strings.Join(fields[:5], " "),
			Command:  strings.Join(fields[6:], " "),
			Source:   source,
		}, true
	}
	if len(fields) < 6 {
		return RemoteCronJob{}, false
	}
	return RemoteCronJob{
		Schedule: strings.Join(fields[:5], " "),
		Command:  strings.Join(fields[5:], " "),
		Source:   source,
	}, true
}

func parseListeningPortLine(line string) (RemoteListeningPort, bool) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return RemoteListeningPort{}, false
	}
	var (
		proto    = "tcp"
		localStr = ""
		procRaw  = ""
	)
	low0 := strings.ToLower(fields[0])
	if low0 == "listen" {
		// ss -tlnpH 格式: LISTEN 0 4096 127.0.0.1:8000 0.0.0.0:* users:(("python",pid=1234,fd=5))
		localStr = fields[3]
		if len(fields) >= 6 {
			procRaw = strings.Join(fields[5:], " ")
		}
	} else if strings.HasPrefix(low0, "tcp") || strings.HasPrefix(low0, "udp") {
		proto = low0
		// netstat -tlnp 或 ss -tulpn: tcp 0 0 0.0.0.0:22 0.0.0.0:* LISTEN 1024/sshd
		if len(fields) >= 4 {
			localStr = fields[3]
		}
		if len(fields) >= 6 {
			procRaw = strings.Join(fields[5:], " ")
		}
	} else {
		return RemoteListeningPort{}, false
	}

	colon := strings.LastIndexByte(localStr, ':')
	if colon < 0 {
		return RemoteListeningPort{}, false
	}
	port, err := strconv.Atoi(strings.TrimSpace(localStr[colon+1:]))
	if err != nil || port <= 0 || port > 65535 {
		return RemoteListeningPort{}, false
	}
	bind := strings.Trim(localStr[:colon], "[]")
	if bind == "" || bind == "*" || bind == "::" {
		bind = "0.0.0.0"
	}
	procName, pid := extractPortProcessInfo(procRaw)
	return RemoteListeningPort{
		Proto:       proto,
		BindAddr:    bind,
		Port:        port,
		ProcessName: procName,
		PID:         pid,
	}, true
}

func extractPortProcessInfo(raw string) (name string, pid int) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0
	}
	// ss 格式: users:(("vllm",pid=4120,fd=12))
	if idx := strings.Index(raw, `("`); idx >= 0 {
		rest := raw[idx+2:]
		if end := strings.IndexByte(rest, '"'); end > 0 {
			name = rest[:end]
		}
		if pIdx := strings.Index(rest, "pid="); pIdx >= 0 {
			num := rest[pIdx+4:]
			end := 0
			for end < len(num) && num[end] >= '0' && num[end] <= '9' {
				end++
			}
			pid, _ = strconv.Atoi(num[:end])
		}
		return name, pid
	}
	// netstat 格式: LISTEN 1024/sshd:
	for _, f := range strings.Fields(raw) {
		if slash := strings.IndexByte(f, '/'); slash > 0 {
			if p, err := strconv.Atoi(f[:slash]); err == nil && p > 0 {
				return strings.TrimSuffix(f[slash+1:], ":"), p
			}
		}
	}
	return "", 0
}

// KillRemoteProcess 向远端指定 PID 发送 SIGTERM 或 SIGKILL
func KillRemoteProcess(ctx context.Context, lease *Lease, pid int, force bool) error {
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if pid <= 1 {
		return fmt.Errorf("refusing to kill protected PID %d", pid)
	}
	sig := "-TERM"
	if force {
		sig = "-KILL"
	}
	runCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out, err := runAuxCommandWithContext(runCtx, lease, fmt.Sprintf("kill %s %d", sig, pid), nil)
	if err != nil {
		return fmt.Errorf("kill %d: %w (%s)", pid, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// DockerContainerAction 对远端指定 Docker 容器执行 start / stop / restart
func DockerContainerAction(ctx context.Context, lease *Lease, containerID, action string) error {
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	id := strings.TrimSpace(containerID)
	if id == "" || strings.ContainsAny(id, " ;|&$`'\"\r\n") {
		return fmt.Errorf("invalid container id")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported docker action %q", action)
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := runAuxCommandWithContext(runCtx, lease, fmt.Sprintf("docker %s %s", action, id), nil)
	if err != nil {
		return fmt.Errorf("docker %s %s: %w (%s)", action, id, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func validateSystemdUnit(unit string) (string, error) {
	u := strings.TrimSpace(unit)
	if u == "" || len(u) > 256 || strings.HasPrefix(u, "-") || strings.HasPrefix(u, ".") || strings.Contains(u, "..") {
		return "", i18n.NewError("t_err_ssh_systemd_invalid_unit", "Invalid systemd unit name", nil, nil)
	}
	for i := 0; i < len(u); i++ {
		c := u[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == '@' || c == ':'
		if !ok {
			return "", i18n.NewError("t_err_ssh_systemd_invalid_unit", "Invalid systemd unit name", nil, nil)
		}
	}
	return u, nil
}

func validateSystemdUnitAndAction(unit, action string) (string, string, error) {
	act := strings.TrimSpace(action)
	switch act {
	case "start", "stop", "restart", "reload":
	default:
		return "", "", i18n.NewError("t_err_ssh_systemd_unsupported_action", "Unsupported systemd action: {action}", i18n.Args{"action": action}, nil)
	}
	u, err := validateSystemdUnit(unit)
	if err != nil {
		return "", "", err
	}
	return u, act, nil
}

// FetchSystemdUnits 采集远端主机全部 systemd service 单元状态列表
func FetchSystemdUnits(ctx context.Context, lease *Lease) ([]RemoteSystemdUnit, error) {
	if lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	cmd := "systemctl list-units --type=service --all --no-pager --no-legend --plain 2>/dev/null | head -n 160"
	out, err := runAuxCommandWithContext(runCtx, lease, cmd, nil)
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("systemctl list-units: %w", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	units := make([]RemoteSystemdUnit, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if u, ok := parseSystemdUnitLine(line); ok {
			units = append(units, u)
		}
	}
	return units, nil
}

// RunSystemctlAction 对远端指定 systemd 服务执行 start / stop / restart / reload（严格白名单与防注入校验）
func RunSystemctlAction(ctx context.Context, lease *Lease, unit, action string) error {
	return RunRemoteSystemdAction(ctx, lease, unit, action)
}

// FetchJournalLogs 读取远端指定 systemd 服务最近 N 行 journalctl 日志（严格校验 unit 名称白名单防注入）
func FetchJournalLogs(ctx context.Context, lease *Lease, unit string, lines int) (string, error) {
	cleanUnit, err := validateSystemdUnit(unit)
	if err != nil {
		return "", err
	}
	if lease == nil || lease.IsClosed() {
		return "", i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if lines <= 0 {
		lines = 100
	}
	if lines > 1000 {
		lines = 1000
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	cmd := fmt.Sprintf("journalctl -u %s -n %d --no-pager 2>&1", cleanUnit, lines)
	out, runErr := runAuxCommandWithContext(runCtx, lease, cmd, nil)
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	if runErr != nil {
		return strings.TrimSpace(text), fmt.Errorf("journalctl -u %s: %w (%s)", cleanUnit, runErr, strings.TrimSpace(text))
	}
	return text, nil
}

// RunRemoteSystemdAction 对远端指定 systemd 服务执行 start / stop / restart / reload（严格白名单与防注入校验）
func RunRemoteSystemdAction(ctx context.Context, lease *Lease, unit, action string) error {
	cleanUnit, cleanAction, err := validateSystemdUnitAndAction(unit, action)
	if err != nil {
		return err
	}
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := fmt.Sprintf("systemctl %s -- %s", cleanAction, cleanUnit)
	out, err := runAuxCommandWithContext(runCtx, lease, cmd, nil)
	if err != nil {
		return fmt.Errorf("systemctl %s %s: %w (%s)", cleanAction, cleanUnit, err, strings.TrimSpace(string(out)))
	}
	return nil
}
