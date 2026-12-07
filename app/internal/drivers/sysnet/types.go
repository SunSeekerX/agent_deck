package sysnet

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ListeningPort 描述一条本机（Windows 或 WSL）正在监听的网络端口与所属进程
type ListeningPort struct {
	Protocol      string `json:"protocol"` // tcp | tcp6 | udp | udp6
	Address       string `json:"address"`
	Port          int    `json:"port"`
	PID           int    `json:"pid"`
	ProcessName   string `json:"processName"`
	ExePath       string `json:"exePath,omitempty"`
	Env           string `json:"env"` // windows | wsl | linux | darwin
	Distro        string `json:"distro,omitempty"`
	ExposedPublic bool   `json:"exposedPublic"`
	Protected     bool   `json:"protected"`
	State         string `json:"state,omitempty"`
}

// DevProcessStat 汇总单个常见开发进程家族的实例数与内存占用
type DevProcessStat struct {
	Category   string  `json:"category"`
	Name       string  `json:"name"`
	Count      int     `json:"count"`
	MemoryMB   float64 `json:"memoryMb"`
	TopPID     int     `json:"topPid"`
	SamplePath string  `json:"samplePath,omitempty"`
}

// GPUSnapshot 描述可选 NVIDIA 显卡显存与温度概览
type GPUSnapshot struct {
	Available   bool    `json:"available"`
	Name        string  `json:"name,omitempty"`
	UsedMB      float64 `json:"usedMb,omitempty"`
	TotalMB     float64 `json:"totalMb,omitempty"`
	UtilPercent float64 `json:"utilPercent,omitempty"`
	TempC       int     `json:"tempC,omitempty"`
}

// LocalPerfSnapshot 汇总本机 CPU、内存、可选 GPU 与高占用开发进程快照
type LocalPerfSnapshot struct {
	CapturedAt     time.Time        `json:"capturedAt"`
	CPUCores       int              `json:"cpuCores"`
	CPUPercent     float64          `json:"cpuPercent"`
	MemUsedMB      float64          `json:"memUsedMb"`
	MemTotalMB     float64          `json:"memTotalMb"`
	MemPercent     float64          `json:"memPercent"`
	GPU            GPUSnapshot      `json:"gpu"`
	DevProcesses   []DevProcessStat `json:"devProcesses"`
	TotalProcesses int              `json:"totalProcesses"`
}

// HostsProfile 描述一份可独立启停与编辑的 Hosts 方案分组
type HostsProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	Content   string    `json:"content"`
	Note      string    `json:"note,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// HostsProfilesStore 为持久化到 <dataDir>/config/hosts_profiles.json 的方案集合
type HostsProfilesStore struct {
	Version   int            `json:"version"`
	UpdatedAt time.Time      `json:"updatedAt,omitempty"`
	Profiles  []HostsProfile `json:"profiles"`
}

// HostsMapping 表示解析后的单条 IP -> 域名列表映射
type HostsMapping struct {
	IP        string   `json:"ip"`
	Hostnames []string `json:"hostnames"`
	Line      int      `json:"line"`
	Source    string   `json:"source"`
	SourceID  string   `json:"sourceId"`
}

// HostsConflict 描述同一域名在相同地址族下映射到多个不同 IP 的冲突
type HostsConflict struct {
	Hostname string   `json:"hostname"`
	IPs      []string `json:"ips"`
	Sources  []string `json:"sources"`
}

// HostsApplyResult 记录将方案写入系统 Hosts 后的快照、提权与 DNS 刷新结果
type HostsApplyResult struct {
	HostsPath    string `json:"hostsPath"`
	SnapshotPath string `json:"snapshotPath,omitempty"`
	UsedElevated bool   `json:"usedElevated"`
	DNSFlushed   bool   `json:"dnsFlushed"`
	ActiveLines  int    `json:"activeLines"`
	Conflicts    int    `json:"conflicts"`
}

// SystemProxyConfig 描述 Windows WinINet 系统代理实时配置
type SystemProxyConfig struct {
	Supported     bool   `json:"supported"`
	Enabled       bool   `json:"enabled"`
	Server        string `json:"server"`
	Override      string `json:"override"`
	AutoConfigURL string `json:"autoConfigUrl"`
	AutoDetect    bool   `json:"autoDetect"`
}

// DNSCompareResult 描述单个 DNS 解析器对目标域名的解析结果与差异判断
type DNSCompareResult struct {
	ServerID   string   `json:"serverId"`
	ServerName string   `json:"serverName"`
	ServerAddr string   `json:"serverAddr"`
	Domain     string   `json:"domain"`
	IPs        []string `json:"ips"`
	LatencyMs  int64    `json:"latencyMs"`
	Error      string   `json:"error,omitempty"`
	Differs    bool     `json:"differs"`
	Suspicious bool     `json:"suspicious"`
}

// TCPingSample 记录单次 TCP 握手延迟探测采样
type TCPingSample struct {
	Seq       int       `json:"seq"`
	Target    string    `json:"target"`
	Resolved  string    `json:"resolved,omitempty"`
	Reachable bool      `json:"reachable"`
	LatencyMs float64   `json:"latencyMs"`
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
}

// TCPingSummary 汇总多轮 TCPing 采样的最小/最大/平均耗时与丢包率
type TCPingSummary struct {
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	LossPct  float64 `json:"lossPct"`
	MinMs    float64 `json:"minMs"`
	MaxMs    float64 `json:"maxMs"`
	AvgMs    float64 `json:"avgMs"`
}

// TLSCertChainEntry 描述证书链中的单个证书摘要
type TLSCertChainEntry struct {
	Subject   string    `json:"subject"`
	Issuer    string    `json:"issuer"`
	NotBefore time.Time `json:"notBefore"`
	NotAfter  time.Time `json:"notAfter"`
	IsCA      bool      `json:"isCa"`
}

// TLSCertInfo 描述远端 HTTPS 证书健康体检结果
type TLSCertInfo struct {
	Target        string              `json:"target"`
	ServerName    string              `json:"serverName"`
	ResolvedIP    string              `json:"resolvedIp,omitempty"`
	TLSVersion    string              `json:"tlsVersion"`
	CipherSuite   string              `json:"cipherSuite"`
	Subject       string              `json:"subject"`
	Issuer        string              `json:"issuer"`
	SANs          []string            `json:"sans"`
	NotBefore     time.Time           `json:"notBefore"`
	NotAfter      time.Time           `json:"notAfter"`
	DaysRemaining int                 `json:"daysRemaining"`
	Expired       bool                `json:"expired"`
	ExpiringSoon  bool                `json:"expiringSoon"`
	Verified      bool                `json:"verified"`
	VerifyError   string              `json:"verifyError,omitempty"`
	Fingerprint   string              `json:"fingerprint"`
	Chain         []TLSCertChainEntry `json:"chain"`
	HandshakeMs   int64               `json:"handshakeMs"`
}

// AdapterKind 标识本机网络适配器类型
type AdapterKind string

const (
	AdapterPhysical  AdapterKind = "physical"
	AdapterProxyTUN  AdapterKind = "proxy_tun"
	AdapterVPN       AdapterKind = "vpn"
	AdapterWSLHyperV AdapterKind = "wsl_hyperv"
	AdapterDocker    AdapterKind = "docker"
	AdapterLoopback  AdapterKind = "loopback"
	AdapterVirtual   AdapterKind = "virtual"
)

// LocalAdapterInfo 描述枚举到的本机网络接口与虚拟适配器分类
type LocalAdapterInfo struct {
	Index         int         `json:"index"`
	Name          string      `json:"name"`
	InterfaceDesc string      `json:"interfaceDesc,omitempty"`
	Kind          AdapterKind `json:"kind"`
	KindTag       string      `json:"kindTag"`
	MAC           string      `json:"mac,omitempty"`
	MTU           int         `json:"mtu"`
	Up            bool        `json:"up"`
	Running       bool        `json:"running"`
	AdminDisabled bool        `json:"adminDisabled,omitempty"`
	CanToggle     bool        `json:"canToggle,omitempty"`
	IPv4Addrs     []string    `json:"ipv4Addrs,omitempty"`
	IPv6Addrs     []string    `json:"ipv6Addrs,omitempty"`
	FlagsText     string      `json:"flagsText,omitempty"`
}

// AdapterToggleResult 汇总单张或多张网卡批量启用/禁用的执行结果
type AdapterToggleResult struct {
	Succeeded []string `json:"succeeded"`
	Failed    []string `json:"failed,omitempty"`
	Error     string   `json:"error,omitempty"`
}

var protectedSystemProcesses = map[string]bool{
	"system":                true,
	"idle":                  true,
	"system idle process":   true,
	"registry":              true,
	"memory compression":    true,
	"smss":                  true,
	"csrss":                 true,
	"wininit":               true,
	"services":              true,
	"lsass":                 true,
	"lsm":                   true,
	"svchost":               true,
	"winlogon":              true,
	"explorer":              true,
	"dwm":                   true,
	"fontdrvhost":           true,
	"sihost":                true,
	"ctfmon":                true,
	"msmpeng":               true,
	"securityhealthservice": true,
	"systemd":               true,
	"init":                  true,
}

// NormalizeProcessBaseName 提取进程基名（去除路径与 .exe 后缀，转小写）
func NormalizeProcessBaseName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ".exe")
	return s
}

// IsProtectedProcess 判断目标 PID/进程名是否属于严禁误杀的系统关键进程或当前进程自身
func IsProtectedProcess(pid int, name string) bool {
	if pid <= 4 || pid == os.Getpid() {
		return true
	}
	norm := NormalizeProcessBaseName(name)
	if norm == "" {
		return false
	}
	return protectedSystemProcesses[norm]
}

// IsExposedAddress 判断监听绑定地址是否对外暴露（0.0.0.0 / :: / 非环回局域网或公网地址）
func IsExposedAddress(addr string) bool {
	clean := strings.TrimSpace(addr)
	clean = strings.TrimPrefix(clean, "[")
	clean = strings.TrimSuffix(clean, "]")
	if zoneIdx := strings.IndexByte(clean, '%'); zoneIdx >= 0 {
		clean = clean[:zoneIdx]
	}
	if clean == "" || clean == "*" || clean == "0.0.0.0" || clean == "::" || clean == "::0" {
		return true
	}
	if strings.EqualFold(clean, "localhost") {
		return false
	}
	ip := net.ParseIP(clean)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return false
	}
	return true
}

// ClassifyDevProcess 识别常见开发与 AI Agent 高占用进程分类
func ClassifyDevProcess(name string) (category string, display string, ok bool) {
	norm := NormalizeProcessBaseName(name)
	if norm == "" {
		return "", "", false
	}
	switch norm {
	case "node", "bun", "deno", "npm", "pnpm", "yarn", "esbuild", "tsx", "next", "vite":
		return "node", "Node.js", true
	case "go", "gopls", "dlv", "compile", "link":
		return "go", "Go", true
	case "docker", "dockerd", "com.docker.backend", "com.docker.build", "docker-desktop", "containerd", "docker-proxy":
		return "docker", "Docker", true
	case "vmmem", "vmmemwsl", "wsl", "wslhost", "wslservice":
		return "wsl", "vmmemWSL", true
	case "claude":
		return "claude", "Claude", true
	case "codex":
		return "codex", "Codex", true
	case "python", "python3", "pythonw", "uv", "uvicorn", "gunicorn", "pytest":
		return "python", "Python", true
	case "java", "javaw", "javac", "gradle", "mvn":
		return "java", "Java", true
	case "cargo", "rustc", "rust-analyzer", "rustup":
		return "cargo", "Cargo / Rust", true
	case "gemini", "grok", "opencode", "kiro", "cursor", "agy":
		return "ai_agent", "AI Agent", true
	default:
		if strings.HasPrefix(norm, "python3.") {
			return "python", "Python", true
		}
		if strings.HasPrefix(norm, "vmmem") {
			return "wsl", "vmmemWSL", true
		}
		return "", "", false
	}
}

// BuildKillCommand 生成便于复制到终端手动执行的进程终止命令
func BuildKillCommand(p ListeningPort) string {
	if p.PID <= 0 {
		return ""
	}
	switch p.Env {
	case "wsl":
		if strings.TrimSpace(p.Distro) != "" {
			return fmt.Sprintf("wsl -d %s -- kill -9 %d", p.Distro, p.PID)
		}
		return fmt.Sprintf("wsl -- kill -9 %d", p.PID)
	case "windows":
		return fmt.Sprintf("taskkill /PID %d /F", p.PID)
	default:
		return fmt.Sprintf("kill -9 %d", p.PID)
	}
}

// BuildConnectAddr 生成可直接访问或测试的监听地址字符串
func BuildConnectAddr(p ListeningPort) string {
	host := p.Address
	if host == "" || host == "0.0.0.0" || host == "*" || host == "::" || host == "::0" {
		host = "127.0.0.1"
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return fmt.Sprintf("[%s]:%d", host, p.Port)
	}
	return fmt.Sprintf("%s:%d", host, p.Port)
}

func splitHostPortLoose(raw string) (addr string, port int, isIPv6 bool, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, false, false
	}
	lastColon := strings.LastIndexByte(s, ':')
	if lastColon < 0 || lastColon == len(s)-1 {
		return "", 0, false, false
	}
	portStr := s[lastColon+1:]
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return "", 0, false, false
	}
	host := s[:lastColon]
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end > 0 {
			host = host[1:end]
		} else {
			host = strings.TrimPrefix(host, "[")
		}
		isIPv6 = true
	}
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	if strings.Contains(host, ":") {
		isIPv6 = true
	}
	if host == "" {
		host = "0.0.0.0"
	}
	return host, p, isIPv6, true
}

// ParseWindowsNetstatOutput 解析 Windows `netstat -ano` 输出，提取全部 TCP/UDP 监听端口
func ParseWindowsNetstatOutput(raw string) []ListeningPort {
	seen := map[string]bool{}
	var out []ListeningPort

	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 4 {
			continue
		}
		protoRaw := strings.ToUpper(fields[0])
		var localAddr, state string
		var pid int
		var err error

		switch protoRaw {
		case "TCP":
			if len(fields) < 5 {
				continue
			}
			localAddr = fields[1]
			state = strings.ToUpper(fields[3])
			if state != "LISTENING" && state != "LISTEN" {
				continue
			}
			pid, err = strconv.Atoi(fields[4])
			if err != nil {
				continue
			}
		case "UDP":
			localAddr = fields[1]
			state = "LISTEN"
			pid, err = strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				continue
			}
		default:
			continue
		}

		addr, port, isV6, ok := splitHostPortLoose(localAddr)
		if !ok {
			continue
		}
		proto := strings.ToLower(protoRaw)
		if isV6 {
			proto += "6"
		}
		dedupKey := fmt.Sprintf("%s|%s|%d|%d", proto, addr, port, pid)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		out = append(out, ListeningPort{
			Protocol:      proto,
			Address:       addr,
			Port:          port,
			PID:           pid,
			Env:           "windows",
			ExposedPublic: IsExposedAddress(addr),
			Protected:     IsProtectedProcess(pid, ""),
			State:         state,
		})
	}
	SortListeningPorts(out)
	return out
}

var ssUsersRe = regexp.MustCompile(`"([^"]+)"\s*,\s*pid=(\d+)`)

// ParseWSLSSOutput 解析 Linux / WSL `ss -tulpn` 输出，合并标记 Env="wsl"（或调用方传入 env）
func ParseWSLSSOutput(raw, distro string) []ListeningPort {
	return parseSSOutputWithEnv(raw, "wsl", distro)
}

func parseSSOutputWithEnv(raw, env, distro string) []ListeningPort {
	seen := map[string]bool{}
	var out []ListeningPort

	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 5 {
			continue
		}
		netid := strings.ToLower(fields[0])
		if netid != "tcp" && netid != "udp" && netid != "tcp6" && netid != "udp6" {
			continue
		}
		state := strings.ToUpper(fields[1])
		if strings.HasPrefix(netid, "tcp") && state != "LISTEN" {
			continue
		}
		if strings.HasPrefix(netid, "udp") && state != "UNCONN" && state != "LISTEN" {
			continue
		}

		localRaw := fields[4]
		addr, port, isV6, ok := splitHostPortLoose(localRaw)
		if !ok {
			continue
		}
		proto := netid
		if isV6 && !strings.HasSuffix(proto, "6") {
			proto += "6"
		}
		if addr == "*" {
			if isV6 {
				addr = "::"
			} else {
				addr = "0.0.0.0"
			}
		}

		var procName string
		var pid int
		if len(fields) >= 7 {
			procCol := strings.Join(fields[6:], " ")
			if m := ssUsersRe.FindStringSubmatch(procCol); len(m) == 3 {
				procName = m[1]
				pid, _ = strconv.Atoi(m[2])
			}
		}

		dedupKey := fmt.Sprintf("%s|%s|%s|%d|%d", env, proto, addr, port, pid)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		out = append(out, ListeningPort{
			Protocol:      proto,
			Address:       addr,
			Port:          port,
			PID:           pid,
			ProcessName:   procName,
			Env:           env,
			Distro:        distro,
			ExposedPublic: IsExposedAddress(addr),
			Protected:     IsProtectedProcess(pid, procName),
			State:         state,
		})
	}
	SortListeningPorts(out)
	return out
}

// SortListeningPorts 按端口号升序、环境与协议稳定排序监听端口列表
func SortListeningPorts(ports []ListeningPort) {
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Port != ports[j].Port {
			return ports[i].Port < ports[j].Port
		}
		if ports[i].Env != ports[j].Env {
			return ports[i].Env < ports[j].Env
		}
		if ports[i].Protocol != ports[j].Protocol {
			return ports[i].Protocol < ports[j].Protocol
		}
		if ports[i].Address != ports[j].Address {
			return ports[i].Address < ports[j].Address
		}
		return ports[i].PID < ports[j].PID
	})
}

// ParseNvidiaSMIOutput 解析 `nvidia-smi --query-gpu=name,memory.used,memory.total,utilization.gpu,temperature.gpu --format=csv,noheader,nounits`
func ParseNvidiaSMIOutput(raw string) GPUSnapshot {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parts := strings.Split(trimmed, ",")
		if len(parts) < 3 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		used, err1 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		total, err2 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
		if err1 != nil || err2 != nil || total <= 0 {
			continue
		}
		var util float64
		var temp int
		if len(parts) >= 4 {
			util, _ = strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		}
		if len(parts) >= 5 {
			temp, _ = strconv.Atoi(strings.TrimSpace(parts[4]))
		}
		return GPUSnapshot{
			Available:   true,
			Name:        name,
			UsedMB:      used,
			TotalMB:     total,
			UtilPercent: util,
			TempC:       temp,
		}
	}
	return GPUSnapshot{}
}

// ClassifyAdapter 按接口名、标志位与 IP 特征自动标注物理网卡、代理 TUN、VPN、WSL2/Hyper-V 与 Docker 虚拟适配器
func ClassifyAdapter(name string, flags net.Flags, ips []string) (AdapterKind, string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if flags&net.FlagLoopback != 0 || lower == "lo" || strings.Contains(lower, "loopback") {
		return AdapterLoopback, "Loopback"
	}
	// Proxy TUN adapters: Clash / Mihomo / Surge / Sing-box / FlClash / Wintun
	switch {
	case strings.Contains(lower, "clash"), strings.Contains(lower, "mihomo"),
		strings.Contains(lower, "meta"), strings.Contains(lower, "flclash"):
		return AdapterProxyTUN, "Clash / Mihomo TUN"
	case strings.Contains(lower, "surge"):
		return AdapterProxyTUN, "Surge TUN"
	case strings.Contains(lower, "sing-box"), strings.Contains(lower, "singbox"),
		strings.Contains(lower, "nekoray"), strings.Contains(lower, "v2ray"),
		strings.Contains(lower, "hiddify"), strings.Contains(lower, "wintun"),
		strings.Contains(lower, "xray"):
		return AdapterProxyTUN, "Proxy TUN"
	}
	// VPN adapters: Tailscale / WireGuard / ZeroTier / OpenVPN
	switch {
	case strings.Contains(lower, "tailscale"):
		return AdapterVPN, "Tailscale"
	case strings.Contains(lower, "wireguard"), lower == "wg0", strings.HasPrefix(lower, "wg"):
		return AdapterVPN, "WireGuard"
	case strings.Contains(lower, "zerotier"), strings.HasPrefix(lower, "zt"):
		return AdapterVPN, "ZeroTier"
	case strings.Contains(lower, "openvpn"), strings.Contains(lower, "tap-windows"),
		strings.Contains(lower, "nordlynx"), strings.Contains(lower, "proton"),
		strings.Contains(lower, "anyconnect"), strings.Contains(lower, "forti"),
		strings.Contains(lower, "vpn"):
		return AdapterVPN, "VPN"
	}
	// Docker virtual networks (exclude "vethernet" prefix so Hyper-V/WSL switches fall through unless containing "docker")
	if strings.Contains(lower, "docker") || strings.HasPrefix(lower, "br-") ||
		(strings.HasPrefix(lower, "veth") && !strings.HasPrefix(lower, "vethernet")) ||
		strings.Contains(lower, "podman") || strings.HasPrefix(lower, "cni") {
		return AdapterDocker, "Docker"
	}
	// WSL2 / Hyper-V switches
	if strings.Contains(lower, "wsl") || strings.Contains(lower, "hyper-v") ||
		strings.Contains(lower, "vethernet") || strings.Contains(lower, "default switch") {
		return AdapterWSLHyperV, "WSL2 / Hyper-V"
	}
	// Generic utun/tun interfaces (frequently Clash/Surge/VPN on Unix/macOS)
	if strings.HasPrefix(lower, "utun") || strings.HasPrefix(lower, "tun") {
		for _, ip := range ips {
			if strings.HasPrefix(ip, "198.18.") || strings.HasPrefix(ip, "198.19.") {
				return AdapterProxyTUN, "Proxy TUN"
			}
			if strings.HasPrefix(ip, "100.") {
				return AdapterVPN, "Tailscale / VPN"
			}
		}
		return AdapterProxyTUN, "TUN"
	}
	// Other virtual hypervisors / pseudo adapters
	if strings.Contains(lower, "vmware") || strings.Contains(lower, "vmnet") ||
		strings.Contains(lower, "virtualbox") || strings.Contains(lower, "vbox") ||
		strings.Contains(lower, "virtual") || strings.Contains(lower, "teredo") ||
		strings.Contains(lower, "bluetooth") || strings.Contains(lower, "npcap") ||
		strings.Contains(lower, "isatap") {
		return AdapterVirtual, "Virtual"
	}
	// Check Clash Fake-IP / Tailscale CGNAT IP hints for unnamed TUNs
	for _, ip := range ips {
		if strings.HasPrefix(ip, "198.18.") || strings.HasPrefix(ip, "198.19.") {
			return AdapterProxyTUN, "Proxy TUN"
		}
	}
	if strings.Contains(lower, "wi-fi") || strings.Contains(lower, "wifi") ||
		strings.Contains(lower, "wlan") || strings.Contains(lower, "wireless") {
		return AdapterPhysical, "Wi-Fi"
	}
	if strings.Contains(lower, "ethernet") || strings.HasPrefix(lower, "eth") ||
		strings.HasPrefix(lower, "en") || strings.Contains(lower, "lan") {
		return AdapterPhysical, "Ethernet"
	}
	return AdapterPhysical, "Physical"
}

// NormalizeHostPort 规整用户输入的主机或 URL，补全默认端口并返回 host 与 host:port
func NormalizeHostPort(raw string, defaultPort int) (host string, hostPort string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("target host is empty")
	}
	if idx := strings.Index(s, "://"); idx >= 0 {
		scheme := strings.ToLower(s[:idx])
		if defaultPort == 0 {
			if scheme == "http" {
				defaultPort = 80
			} else {
				defaultPort = 443
			}
		}
		s = s[idx+3:]
	}
	if slash := strings.IndexAny(s, "/?#"); slash >= 0 {
		s = s[:slash]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", fmt.Errorf("invalid target host")
	}
	if h, p, serr := net.SplitHostPort(s); serr == nil && h != "" && p != "" {
		return h, net.JoinHostPort(h, p), nil
	}
	cleanHost := strings.TrimPrefix(strings.TrimSuffix(s, "]"), "[")
	if defaultPort <= 0 {
		defaultPort = 443
	}
	return cleanHost, net.JoinHostPort(cleanHost, strconv.Itoa(defaultPort)), nil
}

// CleanDomainInput 提取待进行 DNS 解析的纯域名
func CleanDomainInput(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if slash := strings.IndexAny(s, "/?#"); slash >= 0 {
		s = s[:slash]
	}
	if h, _, err := net.SplitHostPort(s); err == nil && h != "" {
		s = h
	}
	s = strings.Trim(s, "[] .")
	return strings.ToLower(s)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func baseExeName(p string) string {
	b := filepath.Base(strings.TrimSpace(p))
	if b == "." || b == `\` || b == "/" {
		return ""
	}
	return b
}
