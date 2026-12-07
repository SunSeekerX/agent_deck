package sysnet

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
)

type dnsServerSpec struct {
	ID   string
	Name string
	Addr string
}

var builtinCompareDNSServers = []dnsServerSpec{
	{ID: "system", Name: "System DNS", Addr: ""},
	{ID: "alidns", Name: "Alibaba DNS", Addr: "223.5.5.5:53"},
	{ID: "cloudflare", Name: "Cloudflare DNS", Addr: "1.1.1.1:53"},
	{ID: "google", Name: "Google DNS", Addr: "8.8.8.8:53"},
}

// CompareDNSServers 并发对比 System DNS、阿里 223.5.5.5、Cloudflare 1.1.1.1、Google 8.8.8.8 的解析结果与耗时，并标注差异/疑似污染
func CompareDNSServers(ctx context.Context, domain string) []DNSCompareResult {
	if ctx == nil {
		ctx = context.Background()
	}
	clean := CleanDomainInput(domain)
	results := make([]DNSCompareResult, len(builtinCompareDNSServers))
	if clean == "" {
		for i, sp := range builtinCompareDNSServers {
			results[i] = DNSCompareResult{
				ServerID:   sp.ID,
				ServerName: sp.Name,
				ServerAddr: sp.Addr,
				Error:      i18n.T("t_sysnet_err_dns_empty_domain"),
			}
		}
		return results
	}

	var wg sync.WaitGroup
	for i, sp := range builtinCompareDNSServers {
		wg.Add(1)
		go func(idx int, spec dnsServerSpec) {
			defer wg.Done()
			results[idx] = querySingleDNSServer(ctx, spec, clean)
		}(i, sp)
	}
	wg.Wait()

	AnalyzeDNSDivergence(results)
	return results
}

func querySingleDNSServer(parent context.Context, spec dnsServerSpec, domain string) DNSCompareResult {
	res := DNSCompareResult{
		ServerID:   spec.ID,
		ServerName: spec.Name,
		ServerAddr: spec.Addr,
		Domain:     domain,
	}
	qctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()

	var resolver *net.Resolver
	if spec.Addr == "" {
		resolver = net.DefaultResolver
	} else {
		serverAddr := spec.Addr
		resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(dctx context.Context, _, _ string) (net.Conn, error) {
				d := &net.Dialer{Timeout: 3500 * time.Millisecond}
				return d.DialContext(dctx, "udp", serverAddr)
			},
		}
	}

	start := time.Now()
	addrs, err := resolver.LookupHost(qctx, domain)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}

	seen := map[string]bool{}
	ips := make([]string, 0, len(addrs))
	for _, a := range addrs {
		ip := net.ParseIP(strings.TrimSpace(a))
		canon := strings.TrimSpace(a)
		if ip != nil {
			canon = ip.String()
		}
		if canon != "" && !seen[canon] {
			seen[canon] = true
			ips = append(ips, canon)
		}
	}
	sort.Strings(ips)
	res.IPs = ips
	return res
}

type dnsResSets struct {
	idx      int
	exact    map[string]bool
	prefixes map[string]bool
	hasPub   bool
	hasBogus bool
}

// AnalyzeDNSDivergence 对比多组 DNS 解析结果，标注差异项（Differs）与疑似污染/劫持项（Suspicious）
func AnalyzeDNSDivergence(results []DNSCompareResult) {
	if len(results) == 0 {
		return
	}

	var valid []dnsResSets
	anyPublic := false
	for i := range results {
		results[i].Differs = false
		results[i].Suspicious = false
		if results[i].Error != "" || len(results[i].IPs) == 0 {
			continue
		}
		exact := map[string]bool{}
		prefixes := map[string]bool{}
		hasPub := false
		hasBogus := false
		for _, ipStr := range results[i].IPs {
			exact[ipStr] = true
			if p := ipNetPrefix(ipStr); p != "" {
				prefixes[p] = true
			}
			if isBogonOrFakeIP(ipStr) {
				hasBogus = true
			} else {
				hasPub = true
				anyPublic = true
			}
		}
		valid = append(valid, dnsResSets{
			idx:      i,
			exact:    exact,
			prefixes: prefixes,
			hasPub:   hasPub,
			hasBogus: hasBogus,
		})
	}
	if len(valid) <= 1 {
		return
	}

	// 计算每个解析器与其他解析器的精确交集数与前缀交集数
	for a := range valid {
		exactMatches := 0
		prefixMatches := 0
		for b := range valid {
			if a == b {
				continue
			}
			if hasMapOverlap(valid[a].exact, valid[b].exact) {
				exactMatches++
			}
			if hasMapOverlap(valid[a].prefixes, valid[b].prefixes) {
				prefixMatches++
			}
		}
		r := &results[valid[a].idx]
		// 若其他解析器返回公网 IP 而当前解析器返回环回/私网/198.18 Fake-IP，高度疑似劫持或本地 Fake-IP 接管
		if anyPublic && valid[a].hasBogus && !valid[a].hasPub {
			r.Differs = true
			r.Suspicious = true
			continue
		}
		if exactMatches == 0 {
			r.Differs = true
		}
		// 若存在至少两个其他解析器互相在同网段达成共识，而当前解析器与所有其他解析器均无任何网段交集，标为疑似污染/异常分流
		if prefixMatches == 0 && hasPeerPrefixConsensus(valid, a) {
			r.Differs = true
			r.Suspicious = true
		}
	}
}

func hasPeerPrefixConsensus(items []dnsResSets, skip int) bool {
	for i := range items {
		if i == skip {
			continue
		}
		for j := i + 1; j < len(items); j++ {
			if j == skip {
				continue
			}
			if hasMapOverlap(items[i].prefixes, items[j].prefixes) {
				return true
			}
		}
	}
	return false
}

func hasMapOverlap(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

func ipNetPrefix(ipStr string) string {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return fmt.Sprintf("v4:%d.%d", v4[0], v4[1])
	}
	v6 := ip.To16()
	if v6 == nil {
		return ""
	}
	return fmt.Sprintf("v6:%02x%02x:%02x%02x", v6[0], v6[1], v6[2], v6[3])
}

func isBogonOrFakeIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// 198.18.0.0/15 (RFC 2544 benchmark / Clash Fake-IP range)
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return true
		}
	}
	return false
}

// RunTCPingSample 执行单次 TCP 握手延迟探测（支持 UI 驱动连续多轮采样）
func RunTCPingSample(ctx context.Context, hostPort string) TCPingSample {
	if ctx == nil {
		ctx = context.Background()
	}
	sample := TCPingSample{
		Target: strings.TrimSpace(hostPort),
		At:     time.Now(),
	}
	_, target, err := NormalizeHostPort(hostPort, 443)
	if err != nil {
		sample.Error = err.Error()
		return sample
	}
	sample.Target = target

	dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	d := &net.Dialer{Timeout: 4 * time.Second}
	t0 := time.Now()
	conn, derr := d.DialContext(dctx, "tcp", target)
	elapsed := float64(time.Since(t0).Microseconds()) / 1000.0
	if derr != nil {
		sample.LatencyMs = math.Round(elapsed*10) / 10
		sample.Error = derr.Error()
		return sample
	}
	if conn.RemoteAddr() != nil {
		sample.Resolved = conn.RemoteAddr().String()
	}
	_ = conn.Close()
	sample.Reachable = true
	sample.LatencyMs = math.Round(elapsed*10) / 10
	return sample
}

// SummarizeTCPing 统计连续 TCPing 采样的发包/收包/丢包率与最小/平均/最大耗时
func SummarizeTCPing(samples []TCPingSample) TCPingSummary {
	sum := TCPingSummary{Sent: len(samples)}
	if len(samples) == 0 {
		return sum
	}
	var total float64
	for _, s := range samples {
		if !s.Reachable {
			continue
		}
		sum.Received++
		total += s.LatencyMs
		if sum.Received == 1 || s.LatencyMs < sum.MinMs {
			sum.MinMs = s.LatencyMs
		}
		if s.LatencyMs > sum.MaxMs {
			sum.MaxMs = s.LatencyMs
		}
	}
	if sum.Received > 0 {
		sum.AvgMs = math.Round((total/float64(sum.Received))*10) / 10
	}
	lost := sum.Sent - sum.Received
	sum.LossPct = math.Round((float64(lost)/float64(sum.Sent))*1000) / 10
	return sum
}

// InspectTLSCert 检查远端 HTTPS 证书主题、颁发者、SAN 域名、生效/过期时间、剩余天数（<14 天预警）与证书链
func InspectTLSCert(ctx context.Context, hostPort string) (TLSCertInfo, error) {
	return InspectTLSCertWithRoots(ctx, hostPort, nil)
}

// InspectTLSCertWithRoots 使用指定根证书池（nil 时回退系统默认根池）检测远端 TLS 证书
func InspectTLSCertWithRoots(ctx context.Context, hostPort string, roots *x509.CertPool) (TLSCertInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host, target, err := NormalizeHostPort(hostPort, 443)
	if err != nil {
		return TLSCertInfo{}, i18n.NewError("t_sysnet_err_tls_invalid_target", "Invalid TLS target host: {target}", i18n.Args{"target": hostPort}, err)
	}

	dctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	serverName := host
	if net.ParseIP(host) != nil {
		serverName = ""
	}
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config: &tls.Config{
			ServerName:         serverName,
			InsecureSkipVerify: true, // 允许完整体检已过期或自签名证书，后续显式执行 x509 Verify
			MinVersion:         tls.VersionTLS10,
		},
	}

	t0 := time.Now()
	rawConn, derr := dialer.DialContext(dctx, "tcp", target)
	handshakeMs := time.Since(t0).Milliseconds()
	if derr != nil {
		return TLSCertInfo{}, i18n.NewError("t_sysnet_err_tls_connect_failed", "TLS handshake failed for {target}", i18n.Args{"target": target}, derr)
	}
	defer rawConn.Close()

	tlsConn, ok := rawConn.(*tls.Conn)
	if !ok {
		return TLSCertInfo{}, fmt.Errorf("unexpected non-TLS connection")
	}
	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return TLSCertInfo{}, i18n.NewError("t_sysnet_err_tls_no_cert", "Remote server returned no TLS certificates", nil, nil)
	}

	leaf := state.PeerCertificates[0]
	now := time.Now()

	interPool := x509.NewCertPool()
	for _, c := range state.PeerCertificates[1:] {
		interPool.AddCert(c)
	}
	verifyOpts := x509.VerifyOptions{
		DNSName:       host,
		Intermediates: interPool,
		Roots:         roots,
		CurrentTime:   now,
	}
	verified := true
	verifyErrMsg := ""
	if _, verr := leaf.Verify(verifyOpts); verr != nil {
		verified = false
		verifyErrMsg = verr.Error()
	}

	sans := make([]string, 0, len(leaf.DNSNames)+len(leaf.IPAddresses))
	sans = append(sans, leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		sans = append(sans, ip.String())
	}

	daysRem := int(math.Floor(leaf.NotAfter.Sub(now).Hours() / 24.0))
	expired := now.After(leaf.NotAfter)
	expiringSoon := !expired && daysRem < 14

	sum256 := sha256.Sum256(leaf.Raw)
	fp := formatHexFingerprint(sum256[:])

	chain := make([]TLSCertChainEntry, 0, len(state.PeerCertificates))
	for _, cert := range state.PeerCertificates {
		chain = append(chain, TLSCertChainEntry{
			Subject:   formatCertName(cert.Subject.CommonName, cert.Subject.Organization, cert.Subject.String()),
			Issuer:    formatCertName(cert.Issuer.CommonName, cert.Issuer.Organization, cert.Issuer.String()),
			NotBefore: cert.NotBefore,
			NotAfter:  cert.NotAfter,
			IsCA:      cert.IsCA,
		})
	}

	resolvedIP := ""
	if tlsConn.RemoteAddr() != nil {
		resolvedIP = tlsConn.RemoteAddr().String()
	}

	return TLSCertInfo{
		Target:        target,
		ServerName:    firstNonEmptyStr(serverName, host),
		ResolvedIP:    resolvedIP,
		TLSVersion:    tlsVersionLabel(state.Version),
		CipherSuite:   tls.CipherSuiteName(state.CipherSuite),
		Subject:       formatCertName(leaf.Subject.CommonName, leaf.Subject.Organization, leaf.Subject.String()),
		Issuer:        formatCertName(leaf.Issuer.CommonName, leaf.Issuer.Organization, leaf.Issuer.String()),
		SANs:          sans,
		NotBefore:     leaf.NotBefore,
		NotAfter:      leaf.NotAfter,
		DaysRemaining: daysRem,
		Expired:       expired,
		ExpiringSoon:  expiringSoon,
		Verified:      verified,
		VerifyError:   verifyErrMsg,
		Fingerprint:   fp,
		Chain:         chain,
		HandshakeMs:   handshakeMs,
	}, nil
}

func formatCertName(cn string, orgs []string, full string) string {
	cn = strings.TrimSpace(cn)
	if cn != "" {
		if len(orgs) > 0 && strings.TrimSpace(orgs[0]) != "" && !strings.EqualFold(orgs[0], cn) {
			return cn + " (" + strings.TrimSpace(orgs[0]) + ")"
		}
		return cn
	}
	if len(orgs) > 0 && strings.TrimSpace(orgs[0]) != "" {
		return strings.TrimSpace(orgs[0])
	}
	return strings.TrimSpace(full)
}

func formatHexFingerprint(raw []byte) string {
	h := strings.ToUpper(hex.EncodeToString(raw))
	var b strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

func tlsVersionLabel(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS10:
		return "TLS 1.0"
	default:
		return fmt.Sprintf("0x%04x", v)
	}
}

// ListLocalAdapters 枚举本机网络接口并自动识别物理网卡、Clash/Mihomo/Surge TUN、Tailscale/WireGuard、WSL2/Hyper-V 与 Docker 虚拟适配器
func ListLocalAdapters() ([]LocalAdapterInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]LocalAdapterInfo, 0, len(ifaces))
	for _, iface := range ifaces {
		var v4s, v6s, rawIPs []string
		if addrs, aerr := iface.Addrs(); aerr == nil {
			for _, a := range addrs {
				s := a.String()
				ipStr := s
				if slash := strings.IndexByte(ipStr, '/'); slash >= 0 {
					ipStr = ipStr[:slash]
				}
				ip := net.ParseIP(ipStr)
				if ip == nil {
					continue
				}
				rawIPs = append(rawIPs, ip.String())
				if ip.To4() != nil {
					v4s = append(v4s, s)
				} else {
					v6s = append(v6s, s)
				}
			}
		}
		kind, tag := ClassifyAdapter(iface.Name, iface.Flags, rawIPs)
		out = append(out, LocalAdapterInfo{
			Index:     iface.Index,
			Name:      iface.Name,
			Kind:      kind,
			KindTag:   tag,
			MAC:       strings.ToUpper(iface.HardwareAddr.String()),
			MTU:       iface.MTU,
			Up:        iface.Flags&net.FlagUp != 0,
			Running:   iface.Flags&net.FlagRunning != 0,
			IPv4Addrs: v4s,
			IPv6Addrs: v6s,
			FlagsText: iface.Flags.String(),
		})
	}

	out = enrichAdaptersPlatform(out)

	kindOrder := func(k AdapterKind) int {
		switch k {
		case AdapterPhysical:
			return 0
		case AdapterProxyTUN:
			return 1
		case AdapterVPN:
			return 2
		case AdapterWSLHyperV:
			return 3
		case AdapterDocker:
			return 4
		case AdapterVirtual:
			return 5
		case AdapterLoopback:
			return 6
		default:
			return 7
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Up != out[j].Up {
			return out[i].Up
		}
		ki, kj := kindOrder(out[i].Kind), kindOrder(out[j].Kind)
		if ki != kj {
			return ki < kj
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}
