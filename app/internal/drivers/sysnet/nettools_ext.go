package sysnet

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	MaxPingCount            = 100
	MaxTracerouteHops       = 30
	MaxPortCheckCount       = 64
	MaxPortCheckConcurrency = 16
)

// PingReply 描述单次 ICMP Ping 回包或超时记录
type PingReply struct {
	Seq       int     `json:"seq"`
	Host      string  `json:"host"`
	LatencyMs float64 `json:"latencyMs"`
	TTL       int     `json:"ttl,omitempty"`
	Reachable bool    `json:"reachable"`
	RawLine   string  `json:"rawLine,omitempty"`
}

// PingSummary 汇总一次 ICMP Ping 测试的发包、收包、丢包与延迟指标
type PingSummary struct {
	Target   string  `json:"target"`
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	LossPct  float64 `json:"lossPct"`
	MinMs    float64 `json:"minMs"`
	AvgMs    float64 `json:"avgMs"`
	MaxMs    float64 `json:"maxMs"`
}

// TracerouteHop 描述路由追踪单跳的序号、RTT 样本与节点地址
type TracerouteHop struct {
	Hop     int      `json:"hop"`
	Address string   `json:"address"`
	RTTs    []string `json:"rtts"`
	Timeout bool     `json:"timeout"`
}

// PortCheckResult 描述单个 TCP 端口连通性探测结果
type PortCheckResult struct {
	Port      int     `json:"port"`
	Status    string  `json:"status"` // "open" | "closed" | "filtered"
	Service   string  `json:"service,omitempty"`
	LatencyMs float64 `json:"latencyMs"`
}

// SubnetInfo 描述 IPv4 / IPv6 CIDR 子网计算完整结果
type SubnetInfo struct {
	Version       int    `json:"version"` // 4 | 6
	CIDR          string `json:"cidr"`
	Address       string `json:"address"`
	PrefixLen     int    `json:"prefixLen"`
	NetworkAddr   string `json:"networkAddr"`
	BroadcastAddr string `json:"broadcastAddr,omitempty"`
	SubnetMask    string `json:"subnetMask,omitempty"`
	WildcardMask  string `json:"wildcardMask,omitempty"`
	FirstUsable   string `json:"firstUsable"`
	LastUsable    string `json:"lastUsable"`
	TotalHosts    string `json:"totalHosts"`
	UsableHosts   string `json:"usableHosts"`
	Scope         string `json:"scope"`
}

// ValidateNetTargetHost 严格校验网络诊断目标主机名/IP，杜绝参数注入与前导连字符
func ValidateNetTargetHost(raw string) (string, error) {
	h := CleanDomainInput(raw)
	if h == "" {
		return "", fmt.Errorf("target host cannot be empty")
	}
	if strings.HasPrefix(h, "-") || len(h) > 253 {
		return "", fmt.Errorf("invalid target host %q", h)
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == ':'
		if !ok {
			return "", fmt.Errorf("unsafe character in target host %q", h)
		}
	}
	return h, nil
}

var (
	rePingTime = regexp.MustCompile(`(?i)(?:time|时间|時間|zeit|temps|время|tiempo)\s*([=<])\s*([0-9]+(?:[.,][0-9]+)?)\s*(?:ms|мс)?`)
	rePingTTL  = regexp.MustCompile(`(?i)\bttl\s*=\s*(\d+)`)
	rePingIP   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b|(?:[0-9a-fA-F]{0,4}:){2,7}[0-9a-fA-F]{0,4}`)
)

// ParsePingReplyLine 解析跨语种 Windows/Unix ping 输出行
func ParsePingReplyLine(line string, seq int) (PingReply, bool) {
	tr := strings.TrimSpace(line)
	if tr == "" {
		return PingReply{}, false
	}
	lo := strings.ToLower(tr)
	if m := rePingTime.FindStringSubmatch(tr); len(m) == 3 {
		valStr := strings.ReplaceAll(m[2], ",", ".")
		ms, err := strconv.ParseFloat(valStr, 64)
		if err == nil {
			if m[1] == "<" && ms <= 1 {
				ms = 0.5
			}
			ttl := 0
			if tm := rePingTTL.FindStringSubmatch(tr); len(tm) == 2 {
				ttl, _ = strconv.Atoi(tm[1])
			}
			host := rePingIP.FindString(tr)
			return PingReply{
				Seq:       seq,
				Host:      host,
				LatencyMs: math.Round(ms*10) / 10,
				TTL:       ttl,
				Reachable: true,
				RawLine:   tr,
			}, true
		}
	}
	timeoutHints := []string{
		"request timed out", "请求超时", "要求已逾時", "zeitüberschreitung",
		"délai d'attente", "превышен интервал", "destination host unreachable", "无法访问目标主机",
	}
	for _, hint := range timeoutHints {
		if strings.Contains(lo, hint) {
			return PingReply{Seq: seq, Reachable: false, RawLine: tr}, true
		}
	}
	return PingReply{}, false
}

// SummarizeICMPPing 汇总 ICMP Ping 采样统计
func SummarizeICMPPing(target string, replies []PingReply) PingSummary {
	sum := PingSummary{Target: target, Sent: len(replies)}
	if len(replies) == 0 {
		return sum
	}
	var total float64
	for _, r := range replies {
		if !r.Reachable {
			continue
		}
		sum.Received++
		total += r.LatencyMs
		if sum.Received == 1 || r.LatencyMs < sum.MinMs {
			sum.MinMs = r.LatencyMs
		}
		if r.LatencyMs > sum.MaxMs {
			sum.MaxMs = r.LatencyMs
		}
	}
	if sum.Received > 0 {
		sum.AvgMs = math.Round((total/float64(sum.Received))*10) / 10
	}
	lost := sum.Sent - sum.Received
	sum.LossPct = math.Round((float64(lost)/float64(sum.Sent))*1000) / 10
	return sum
}

// RunICMPPing 以有界发包数与可取消上下文执行系统 ICMP Ping，逐包实时回调
func RunICMPPing(ctx context.Context, target string, count int, onReply func(PingReply)) ([]PingReply, PingSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host, err := ValidateNetTargetHost(target)
	if err != nil {
		return nil, PingSummary{}, err
	}
	if count <= 0 {
		count = 4
	}
	if count > MaxPingCount {
		count = MaxPingCount
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(count*3+10)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "ping.exe", "-n", strconv.Itoa(count), "-w", "2000", host)
	} else {
		cmd = exec.CommandContext(runCtx, "ping", "-c", strconv.Itoa(count), "-W", "2", host)
	}
	hideNetToolWindow(cmd)

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, PingSummary{}, err
	}
	if err := cmd.Start(); err != nil {
		return nil, PingSummary{}, err
	}

	var replies []PingReply
	var firstDiagLine string
	sc := bufio.NewScanner(stdout)
	seq := 0
	for sc.Scan() {
		line := sc.Text()
		if rep, ok := ParsePingReplyLine(line, seq+1); ok {
			seq++
			if rep.Host == "" {
				rep.Host = host
			}
			replies = append(replies, rep)
			if onReply != nil {
				onReply(rep)
			}
		} else if firstDiagLine == "" {
			if tr := strings.TrimSpace(line); tr != "" {
				firstDiagLine = tr
			}
		}
	}
	scanErr := sc.Err()
	waitErr := cmd.Wait()
	if runCtx.Err() != nil {
		return replies, SummarizeICMPPing(host, replies), runCtx.Err()
	}
	if scanErr != nil {
		return replies, SummarizeICMPPing(host, replies), scanErr
	}
	if waitErr != nil && len(replies) == 0 {
		detail := strings.TrimSpace(stderrBuf.String())
		if detail == "" {
			detail = firstDiagLine
		}
		if detail != "" {
			return nil, SummarizeICMPPing(host, nil), fmt.Errorf("ping failed: %s", detail)
		}
		return nil, SummarizeICMPPing(host, nil), fmt.Errorf("ping failed: %w", waitErr)
	}
	return replies, SummarizeICMPPing(host, replies), nil
}

var reHopLine = regexp.MustCompile(`^\s*(\d{1,2})\s+(.+)$`)
var reHopRTT = regexp.MustCompile(`(?i)(?:<\s*1|\d+(?:\.\d+)?)\s*ms|\*`)

// ParseTracerouteHopLine 解析单行 tracert / traceroute 跳数输出
func ParseTracerouteHopLine(line string) (TracerouteHop, bool) {
	m := reHopLine.FindStringSubmatch(line)
	if len(m) != 3 {
		return TracerouteHop{}, false
	}
	hopNum, err := strconv.Atoi(m[1])
	if err != nil || hopNum < 1 || hopNum > MaxTracerouteHops {
		return TracerouteHop{}, false
	}
	rest := strings.TrimSpace(m[2])
	rtts := reHopRTT.FindAllString(rest, 3)
	addr := rePingIP.FindString(rest)
	allStar := len(rtts) > 0
	for _, r := range rtts {
		if strings.TrimSpace(r) != "*" {
			allStar = false
			break
		}
	}
	timeout := addr == "" && (allStar || strings.Contains(strings.ToLower(rest), "timed out") || strings.Contains(rest, "超时"))
	if timeout {
		addr = "*"
	}
	if addr == "" && len(rtts) == 0 {
		return TracerouteHop{}, false
	}
	return TracerouteHop{
		Hop:     hopNum,
		Address: addr,
		RTTs:    rtts,
		Timeout: timeout,
	}, true
}

// RunTraceroute 执行可取消的路由追踪（-d/-n 跳过慢速反向 DNS），逐跳实时回调
func RunTraceroute(ctx context.Context, target string, maxHops int, onHop func(TracerouteHop)) ([]TracerouteHop, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host, err := ValidateNetTargetHost(target)
	if err != nil {
		return nil, err
	}
	if maxHops <= 0 {
		maxHops = 20
	}
	if maxHops > MaxTracerouteHops {
		maxHops = MaxTracerouteHops
	}

	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "tracert.exe", "-d", "-h", strconv.Itoa(maxHops), "-w", "1500", host)
	} else {
		cmd = exec.CommandContext(runCtx, "traceroute", "-n", "-m", strconv.Itoa(maxHops), "-w", "2", host)
	}
	hideNetToolWindow(cmd)

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var hops []TracerouteHop
	var firstDiagLine string
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		if hop, ok := ParseTracerouteHopLine(line); ok {
			hops = append(hops, hop)
			if onHop != nil {
				onHop(hop)
			}
		} else if firstDiagLine == "" {
			if tr := strings.TrimSpace(line); tr != "" {
				firstDiagLine = tr
			}
		}
	}
	scanErr := sc.Err()
	waitErr := cmd.Wait()
	if runCtx.Err() != nil {
		return hops, runCtx.Err()
	}
	if scanErr != nil {
		return hops, scanErr
	}
	if waitErr != nil && len(hops) == 0 {
		detail := strings.TrimSpace(stderrBuf.String())
		if detail == "" {
			detail = firstDiagLine
		}
		if detail != "" {
			return nil, fmt.Errorf("traceroute failed: %s", detail)
		}
		return nil, fmt.Errorf("traceroute failed: %w", waitErr)
	}
	return hops, nil
}

// ParsePortSpec 解析端口清单（如 "22, 80, 443, 8000-8005"），去重排序并限制最大 64 端口
func ParsePortSpec(spec string) ([]int, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return nil, fmt.Errorf("port list cannot be empty")
	}
	seen := map[int]bool{}
	var ports []int
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t'
	})
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if dash := strings.IndexByte(tok, '-'); dash > 0 {
			lo, err1 := strconv.Atoi(strings.TrimSpace(tok[:dash]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(tok[dash+1:]))
			if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi {
				return nil, fmt.Errorf("invalid port range %q", tok)
			}
			for p := lo; p <= hi; p++ {
				if !seen[p] {
					seen[p] = true
					ports = append(ports, p)
					if len(ports) > MaxPortCheckCount {
						return nil, fmt.Errorf("too many ports (max %d)", MaxPortCheckCount)
					}
				}
			}
			continue
		}
		p, err := strconv.Atoi(tok)
		if err != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("invalid port %q", tok)
		}
		if !seen[p] {
			seen[p] = true
			ports = append(ports, p)
			if len(ports) > MaxPortCheckCount {
				return nil, fmt.Errorf("too many ports (max %d)", MaxPortCheckCount)
			}
		}
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("no valid ports specified")
	}
	sort.Ints(ports)
	return ports, nil
}

// CheckTCPPorts 有界并发检测最多 64 个 TCP 端口连通性，精确区分 open / closed / filtered
func CheckTCPPorts(ctx context.Context, targetHost string, ports []int, timeout time.Duration) ([]PortCheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host, err := ValidateNetTargetHost(targetHost)
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("port list is empty")
	}
	if len(ports) > MaxPortCheckCount {
		ports = ports[:MaxPortCheckCount]
	}
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}

	results := make([]PortCheckResult, len(ports))
	sem := make(chan struct{}, MaxPortCheckConcurrency)
	var wg sync.WaitGroup

	for i, port := range ports {
		wg.Add(1)
		go func(idx, p int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = PortCheckResult{Port: p, Status: "filtered", Service: wellKnownPortName(p)}
				return
			}
			addr := net.JoinHostPort(host, strconv.Itoa(p))
			d := &net.Dialer{Timeout: timeout}
			t0 := time.Now()
			conn, derr := d.DialContext(ctx, "tcp", addr)
			elapsed := math.Round((float64(time.Since(t0).Microseconds())/1000.0)*10) / 10
			res := PortCheckResult{
				Port:      p,
				Service:   wellKnownPortName(p),
				LatencyMs: elapsed,
			}
			if derr == nil {
				_ = conn.Close()
				res.Status = "open"
			} else if isConnRefusedError(derr) {
				res.Status = "closed"
			} else {
				res.Status = "filtered"
			}
			results[idx] = res
		}(i, port)
	}
	wg.Wait()
	return results, nil
}

func isConnRefusedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	lo := strings.ToLower(err.Error())
	return strings.Contains(lo, "connection refused") || strings.Contains(lo, "actively refused")
}

func wellKnownPortName(port int) string {
	switch port {
	case 21:
		return "FTP"
	case 22:
		return "SSH"
	case 23:
		return "Telnet"
	case 25:
		return "SMTP"
	case 53:
		return "DNS"
	case 80:
		return "HTTP"
	case 110:
		return "POP3"
	case 143:
		return "IMAP"
	case 443:
		return "HTTPS"
	case 445:
		return "SMB"
	case 1433:
		return "MSSQL"
	case 3000:
		return "Dev HTTP"
	case 3306:
		return "MySQL"
	case 3389:
		return "RDP"
	case 5432:
		return "PostgreSQL"
	case 5900:
		return "VNC"
	case 6379:
		return "Redis"
	case 6443:
		return "K8s API"
	case 7890:
		return "Proxy"
	case 8080:
		return "HTTP-Alt"
	case 8443:
		return "HTTPS-Alt"
	case 9000:
		return "MinIO/PHP"
	case 27017:
		return "MongoDB"
	default:
		return ""
	}
}

// ParseMACAddress 解析冒号、连字符或 Cisco 点分格式（aabb.ccdd.eeff）的 6 字节 MAC 地址
func ParseMACAddress(raw string) ([6]byte, error) {
	var mac [6]byte
	s := strings.TrimSpace(raw)
	cleaned := strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(s)
	if len(cleaned) != 12 {
		return mac, fmt.Errorf("invalid MAC address %q", raw)
	}
	b, err := hex.DecodeString(cleaned)
	if err != nil || len(b) != 6 {
		return mac, fmt.Errorf("invalid MAC address %q", raw)
	}
	copy(mac[:], b)
	return mac, nil
}

// BuildWoLMagicPacket 构造标准 102 字节 Wake-on-LAN 魔术包（6×0xFF + 16×6 字节 MAC）
func BuildWoLMagicPacket(mac [6]byte) []byte {
	pkt := make([]byte, 102)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(pkt[6+i*6:6+(i+1)*6], mac[:])
	}
	return pkt
}

// SendWakeOnLAN 向指定广播地址（默认 255.255.255.255:9）发送标准 Wake-on-LAN 魔术包
func SendWakeOnLAN(macStr, broadcastAddr string, port int) (string, error) {
	mac, err := ParseMACAddress(macStr)
	if err != nil {
		return "", err
	}
	bcast := strings.TrimSpace(broadcastAddr)
	if bcast == "" {
		bcast = "255.255.255.255"
	}
	if net.ParseIP(bcast) == nil {
		return "", fmt.Errorf("invalid broadcast IP %q", bcast)
	}
	if port <= 0 || port > 65535 {
		port = 9
	}
	pkt := BuildWoLMagicPacket(mac)
	target := net.JoinHostPort(bcast, strconv.Itoa(port))
	conn, err := net.DialTimeout("udp4", target, 3*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if _, err := conn.Write(pkt); err != nil {
		return "", err
	}
	formatted := fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", mac[0], mac[1], mac[2], mac[3], mac[4], mac[5])
	return formatted, nil
}

// CalculateSubnet 纯 Go 瞬时解析 IPv4 / IPv6 CIDR 并计算网络地址、广播、子网掩码、反掩码、可用范围与地址类型
func CalculateSubnet(cidrInput string) (SubnetInfo, error) {
	raw := strings.TrimSpace(cidrInput)
	if raw == "" {
		return SubnetInfo{}, fmt.Errorf("CIDR input cannot be empty")
	}
	// 兼容仅输入裸 IP 时默认补 /24 (IPv4) 或 /64 (IPv6)
	if !strings.Contains(raw, "/") {
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			return SubnetInfo{}, fmt.Errorf("invalid IP or CIDR %q", cidrInput)
		}
		if addr.Is4() {
			raw = addr.String() + "/24"
		} else {
			raw = addr.String() + "/64"
		}
	}
	pref, err := netip.ParsePrefix(raw)
	if err != nil {
		return SubnetInfo{}, fmt.Errorf("invalid CIDR %q", cidrInput)
	}
	addr := pref.Addr()
	bits := pref.Bits()
	masked := pref.Masked()

	if addr.Is4() {
		a4 := masked.Addr().As4()
		netInt := uint32(a4[0])<<24 | uint32(a4[1])<<16 | uint32(a4[2])<<8 | uint32(a4[3])
		var mask uint32
		if bits > 0 {
			mask = ^uint32(0) << (32 - bits)
		}
		wildcard := ^mask
		bcastInt := netInt | wildcard
		total := uint64(1) << (32 - bits)

		firstInt, lastInt := netInt, bcastInt
		var usable uint64
		switch {
		case bits == 32:
			usable = 1
		case bits == 31:
			usable = 2
		default:
			firstInt = netInt + 1
			lastInt = bcastInt - 1
			if total >= 2 {
				usable = total - 2
			}
		}
		return SubnetInfo{
			Version:       4,
			CIDR:          masked.String(),
			Address:       addr.String(),
			PrefixLen:     bits,
			NetworkAddr:   u32ToIPv4(netInt),
			BroadcastAddr: u32ToIPv4(bcastInt),
			SubnetMask:    u32ToIPv4(mask),
			WildcardMask:  u32ToIPv4(wildcard),
			FirstUsable:   u32ToIPv4(firstInt),
			LastUsable:    u32ToIPv4(lastInt),
			TotalHosts:    strconv.FormatUint(total, 10),
			UsableHosts:   strconv.FormatUint(usable, 10),
			Scope:         classifyNetipScope(addr),
		}, nil
	}

	// IPv6 128-bit 计算
	a16 := masked.Addr().As16()
	netBig := new(big.Int).SetBytes(a16[:])
	hostBits := uint(128 - bits)
	totalBig := new(big.Int).Lsh(big.NewInt(1), hostBits)
	lastBig := new(big.Int).Add(netBig, new(big.Int).Sub(totalBig, big.NewInt(1)))
	lastBytes := make([]byte, 16)
	lb := lastBig.Bytes()
	copy(lastBytes[16-len(lb):], lb)
	lastAddr, _ := netip.AddrFromSlice(lastBytes)

	return SubnetInfo{
		Version:     6,
		CIDR:        masked.String(),
		Address:     addr.String(),
		PrefixLen:   bits,
		NetworkAddr: masked.Addr().String(),
		FirstUsable: masked.Addr().String(),
		LastUsable:  lastAddr.String(),
		TotalHosts:  totalBig.String(),
		UsableHosts: totalBig.String(),
		Scope:       classifyNetipScope(addr),
	}, nil
}

func u32ToIPv4(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func classifyNetipScope(addr netip.Addr) string {
	if addr.IsLoopback() {
		return "loopback"
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return "link_local"
	}
	if addr.IsMulticast() {
		return "multicast"
	}
	if addr.IsPrivate() {
		if addr.Is6() {
			return "ula_fc00"
		}
		return "private_rfc1918"
	}
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return "cgnat_rfc6598"
		}
	}
	return "public"
}
