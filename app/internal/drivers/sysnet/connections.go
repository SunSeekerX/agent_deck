package sysnet

import (
	"net"
	"sort"
	"strings"
)

// ActiveConnection 描述本机一条活跃 TCP 外连（ESTABLISHED / SYN_SENT）与归属进程
type ActiveConnection struct {
	Protocol    string `json:"protocol"` // tcp | tcp6
	LocalAddr   string `json:"localAddr"`
	LocalPort   int    `json:"localPort"`
	RemoteAddr  string `json:"remoteAddr"`
	RemotePort  int    `json:"remotePort"`
	State       string `json:"state"`
	PID         int    `json:"pid"`
	ProcessName string `json:"processName"`
	ExePath     string `json:"exePath,omitempty"`
	Category    string `json:"category,omitempty"` // ai_agent | claude | codex | node | go | browser | proxy | system | other
	IsPrivate   bool   `json:"isPrivate"`
}

// ConnectionProcessGroup 按进程聚合本机活跃外连，供链路地图与筛选栏使用
type ConnectionProcessGroup struct {
	ProcessName string             `json:"processName"`
	Category    string             `json:"category"`
	PIDs        []int              `json:"pids"`
	TotalConns  int                `json:"totalConns"`
	PublicConns int                `json:"publicConns"`
	RemoteIPs   []string           `json:"remoteIps"`
	Connections []ActiveConnection `json:"connections"`
}

// IsPublicRemoteIP 判断远端 IP 是否为真实公网可定位地址（排除环回、私网、未指定、链路本地及 Fake-IP）
func IsPublicRemoteIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 排除 CGNAT 100.64.0.0/10 与 Clash Fake-IP 198.18.0.0/15
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return false
		}
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return false
		}
	}
	return true
}

// ClassifyConnectionProcess 将进程名归类为 AI Agent / 开发工具 / 代理客户端 / 浏览器 / 其他
func ClassifyConnectionProcess(name string) string {
	norm := NormalizeProcessBaseName(name)
	if norm == "" {
		return "other"
	}
	if cat, _, ok := ClassifyDevProcess(norm); ok {
		return cat
	}
	switch {
	case strings.Contains(norm, "clash"), strings.Contains(norm, "mihomo"),
		strings.Contains(norm, "v2ray"), strings.Contains(norm, "xray"),
		strings.Contains(norm, "sing-box"), strings.Contains(norm, "singbox"),
		strings.Contains(norm, "hiddify"), strings.Contains(norm, "flclash"),
		strings.Contains(norm, "surge"), strings.Contains(norm, "nekoray"),
		strings.Contains(norm, "tailscaled"), strings.Contains(norm, "wireguard"):
		return "proxy"
	case strings.Contains(norm, "chrome"), strings.Contains(norm, "msedge"),
		strings.Contains(norm, "firefox"), strings.Contains(norm, "brave"),
		strings.Contains(norm, "arc"), strings.Contains(norm, "opera"):
		return "browser"
	case strings.Contains(norm, "code"), strings.Contains(norm, "cursor"),
		strings.Contains(norm, "antigravity"), strings.Contains(norm, "kiro"),
		strings.Contains(norm, "windsurf"), strings.Contains(norm, "zed"),
		strings.Contains(norm, "agent_deck"):
		return "ai_agent"
	case IsProtectedProcess(0, norm):
		return "system"
	default:
		return "other"
	}
}

// GroupActiveConnectionsByProcess 将外连清单按进程聚合（按公网连接数与总连接数降序）
func GroupActiveConnectionsByProcess(conns []ActiveConnection) []ConnectionProcessGroup {
	type bucket struct {
		grp    ConnectionProcessGroup
		pidSet map[int]bool
		ipSet  map[string]bool
	}
	byProc := map[string]*bucket{}
	for _, c := range conns {
		name := strings.TrimSpace(c.ProcessName)
		if name == "" {
			name = "unknown"
		}
		key := strings.ToLower(name)
		b := byProc[key]
		if b == nil {
			cat := c.Category
			if cat == "" {
				cat = ClassifyConnectionProcess(name)
			}
			b = &bucket{
				grp: ConnectionProcessGroup{
					ProcessName: name,
					Category:    cat,
				},
				pidSet: map[int]bool{},
				ipSet:  map[string]bool{},
			}
			byProc[key] = b
		}
		b.grp.TotalConns++
		if !c.IsPrivate {
			b.grp.PublicConns++
		}
		if c.PID > 0 && !b.pidSet[c.PID] {
			b.pidSet[c.PID] = true
			b.grp.PIDs = append(b.grp.PIDs, c.PID)
		}
		if c.RemoteAddr != "" && !b.ipSet[c.RemoteAddr] {
			b.ipSet[c.RemoteAddr] = true
			b.grp.RemoteIPs = append(b.grp.RemoteIPs, c.RemoteAddr)
		}
		b.grp.Connections = append(b.grp.Connections, c)
	}

	out := make([]ConnectionProcessGroup, 0, len(byProc))
	for _, b := range byProc {
		sort.Ints(b.grp.PIDs)
		sort.Strings(b.grp.RemoteIPs)
		out = append(out, b.grp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PublicConns != out[j].PublicConns {
			return out[i].PublicConns > out[j].PublicConns
		}
		if out[i].TotalConns != out[j].TotalConns {
			return out[i].TotalConns > out[j].TotalConns
		}
		return strings.ToLower(out[i].ProcessName) < strings.ToLower(out[j].ProcessName)
	})
	return out
}
