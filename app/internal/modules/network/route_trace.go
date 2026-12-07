package netcheck

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
)

// RouteHop 描述单跳路由（含持续 MTR 统计、延迟火花序列、地理坐标、ASN 与线路标签）
type RouteHop struct {
	TTL        int       `json:"ttl"`
	IP         string    `json:"ip,omitempty"`
	Hostname   string    `json:"hostname,omitempty"`
	Geo        GeoPoint  `json:"geo"`
	RouteTag   string    `json:"routeTag,omitempty"`
	Sent       int       `json:"sent"`
	Received   int       `json:"received"`
	LossPct    float64   `json:"lossPct"`
	LastMs     float64   `json:"lastMs"`
	AvgMs      float64   `json:"avgMs"`
	BestMs     float64   `json:"bestMs"`
	WorstMs    float64   `json:"worstMs"`
	StDevMs    float64   `json:"stdevMs"`
	RecentMs   []float64 `json:"recentMs,omitempty"` // 最近最多 20 次采样（-1 表示超时），供行内延迟火花条绘制
	IsTarget   bool      `json:"isTarget"`
	IsProxyHop bool      `json:"isProxyHop"`
	IsLocalHop bool      `json:"isLocalHop"`
	Synthetic  bool      `json:"synthetic,omitempty"` // 逻辑拓扑节点（无独立 ICMP/TCP 采样，严禁捏造延迟或收包数）
	Proto      string    `json:"proto,omitempty"`
	sumMs      float64
	sumSqMs    float64
}

// RouteTraceSession 汇总一次路由追踪或持续 MTR 会话的完整拓扑与跳数明细
type RouteTraceSession struct {
	TargetInput     string     `json:"targetInput"`
	TargetHost      string     `json:"targetHost"`
	TargetIP        string     `json:"targetIp,omitempty"`
	TargetPort      int        `json:"targetPort"`
	Mode            ProxyMode  `json:"mode"`
	EffectiveProxy  string     `json:"effectiveProxy,omitempty"`
	Continuous      bool       `json:"continuous"`
	Running         bool       `json:"running"`
	Rounds          int        `json:"rounds"`
	MaxHops         int        `json:"maxHops"`
	Origin          GeoPoint   `json:"origin"`
	ProxyNode       *GeoPoint  `json:"proxyNode,omitempty"`
	Hops            []RouteHop `json:"hops"`
	Reached         bool       `json:"reached"`
	PrimaryRoute    string     `json:"primaryRoute,omitempty"` // 识别出的核心骨干线路标签（如 CN2 GIA / CU 9929 / CMI / CT 163）
	TotalDistanceKm float64    `json:"totalDistanceKm,omitempty"`
	StartedAt       time.Time  `json:"startedAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	Error           string     `json:"error,omitempty"`
}

// RouteTraceOptions 控制单次追踪或持续 MTR 采样行为
type RouteTraceOptions struct {
	Target         string
	Mode           ProxyMode
	CustomProxy    string
	MaxHops        int
	Continuous     bool
	MaxRounds      int
	RoundInterval  time.Duration
	HopTimeout     time.Duration
	Origin         GeoPoint
	ProxyExit      *GeoPoint
	ProbeHopFunc   func(ctx context.Context, dstIP string, ttl int, timeout time.Duration) sysnet.TraceHopProbe
	ProbeTCPFunc   func(ctx context.Context, dstIP string, port int, ttl int, timeout time.Duration) sysnet.TraceHopProbe
	ProxyProbeFunc func(ctx context.Context, client *http.Client, targetURL string, timeout time.Duration) sysnet.TraceHopProbe
	ResolveFunc    func(ctx context.Context, raw string) (sysnet.TraceTargetResolution, error)
	ReverseDNSFunc func(ctx context.Context, ip string) string
}

// BuiltinTracePresets 返回链路地图顶部一键快速追踪的常用 AI / 开发者目标预设
var BuiltinTracePresets = []struct {
	ID     string
	Label  string
	Target string
}{
	{ID: "openai", Label: "OpenAI API", Target: "api.openai.com"},
	{ID: "anthropic", Label: "Anthropic", Target: "api.anthropic.com"},
	{ID: "github", Label: "GitHub", Target: "github.com"},
	{ID: "cloudflare", Label: "Cloudflare", Target: "1.1.1.1"},
	{ID: "google", Label: "Google DNS", Target: "8.8.8.8"},
	{ID: "aliyun", Label: "Aliyun DNS", Target: "223.5.5.5"},
}

// RunRouteTrace 执行免管理员并发逐跳路由追踪或持续 MTR 采样，严格遵守代理模式与绕过规则，流式推送跳数、rDNS 与 GeoIP 坐标更新
func RunRouteTrace(
	ctx context.Context,
	opts RouteTraceOptions,
	resolver *GeoResolver,
	onUpdate func(RouteTraceSession),
) RouteTraceSession {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Mode == "" {
		opts.Mode = ProxyAuto
	}
	if opts.MaxHops <= 0 || opts.MaxHops > 32 {
		opts.MaxHops = 22
	}
	if opts.HopTimeout <= 0 {
		opts.HopTimeout = 1350 * time.Millisecond
	}
	if opts.RoundInterval <= 0 {
		opts.RoundInterval = 1100 * time.Millisecond
	}
	roundsTarget := 3
	if opts.Continuous {
		roundsTarget = opts.MaxRounds
		if roundsTarget <= 0 {
			roundsTarget = 60
		}
	} else if opts.MaxRounds > 0 {
		roundsTarget = opts.MaxRounds
	}

	probeHop := opts.ProbeHopFunc
	if probeHop == nil {
		probeHop = sysnet.ProbeICMPHop
	}
	probeTCP := opts.ProbeTCPFunc
	if probeTCP == nil {
		probeTCP = sysnet.ProbeTCPConnect
	}
	proxyProbe := opts.ProxyProbeFunc
	if proxyProbe == nil {
		proxyProbe = probeViaHTTPProxyClient
	}
	resolveTarget := opts.ResolveFunc
	if resolveTarget == nil {
		resolveTarget = sysnet.ResolveTraceTarget
	}
	rdnsFn := opts.ReverseDNSFunc
	if rdnsFn == nil {
		rdnsFn = sysnet.ReverseDNS
	}

	origin := opts.Origin
	if !origin.HasCoords() {
		origin = DefaultLocalAnchor()
	}

	sess := &RouteTraceSession{
		TargetInput: strings.TrimSpace(opts.Target),
		Mode:        opts.Mode,
		Continuous:  opts.Continuous,
		Running:     true,
		MaxHops:     opts.MaxHops,
		Origin:      origin,
		ProxyNode:   opts.ProxyExit,
		StartedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	emit := func() {
		if onUpdate == nil {
			return
		}
		cp := *sess
		cp.Hops = append([]RouteHop(nil), sess.Hops...)
		for i := range cp.Hops {
			cp.Hops[i].RecentMs = append([]float64(nil), sess.Hops[i].RecentMs...)
		}
		cp.PrimaryRoute = inferPrimaryRouteTag(cp.Hops)
		cp.TotalDistanceKm = computeRouteDistanceKm(cp.Origin, cp.Hops)
		onUpdate(cp)
	}

	// 1. 严格校验代理配置：显式自定义代理或代理初始化失败时立即报错中止，绝不静默回退直连探测
	proxyURL, _, noProxy, sysOverride, perr := ResolveEffectiveProxyWithBypass(opts.Mode, opts.CustomProxy)
	if perr != nil {
		sess.Running = false
		sess.Error = RedactEmbeddedCredentials(i18n.FormatError(perr))
		sess.UpdatedAt = time.Now()
		emit()
		return *sess
	}
	safeProxy := RedactProxyURL(proxyURL)
	sess.EffectiveProxy = safeProxy

	geoClient, cerr := BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, max(opts.HopTimeout, 4*time.Second))
	if cerr != nil {
		sess.Running = false
		sess.Error = RedactEmbeddedCredentials(i18n.FormatError(cerr))
		sess.UpdatedAt = time.Now()
		emit()
		return *sess
	}
	defer geoClient.CloseIdleConnections()

	// 2. 先规范化目标 host/port（defaultPort=0 自动保留 http->80 / https->443），判断是否命中显式代理路径
	normHost, normHostPort, nerr := sysnet.NormalizeHostPort(opts.Target, 0)
	if nerr != nil {
		sess.Running = false
		sess.Error = nerr.Error()
		sess.UpdatedAt = time.Now()
		emit()
		return *sess
	}
	normPort := 443
	if _, pStr, splitErr := net.SplitHostPort(normHostPort); splitErr == nil {
		if pNum, convErr := strconv.Atoi(pStr); convErr == nil && pNum > 0 && pNum <= 65535 {
			normPort = pNum
		}
	}
	sess.TargetHost = normHost
	sess.TargetPort = normPort

	useProxyForTarget := proxyURL != "" && !shouldBypassProxy(normHostPort, noProxy, sysOverride)
	if useProxyForTarget {
		// 显式走 HTTP/SOCKS5 代理时严禁绕过代理直发 ICMP/TCP：真实测量本机->代理入口与经代理端到端 RTT
		return runProxyRoutedTrace(ctx, sess, opts, proxyURL, geoClient, resolver, roundsTarget, probeTCP, proxyProbe, emit)
	}

	// 命中绕过规则或未启用代理，诚实清空 EffectiveProxy 后走直连追踪
	sess.EffectiveProxy = ""

	resolved, rerr := resolveTarget(ctx, opts.Target)
	if rerr != nil {
		sess.Running = false
		sess.Error = rerr.Error()
		sess.UpdatedAt = time.Now()
		emit()
		return *sess
	}
	sess.TargetHost = resolved.Host
	sess.TargetIP = resolved.ResolvedIP
	sess.TargetPort = resolved.Port
	emit()

	// 3. 系统处于 Fake-IP (198.18.0.0/15) 透明代理接管时：标注逻辑 TUN/出口节点（不捏造延迟），按真实轮次持续测量目标 TCP RTT
	if strings.HasPrefix(resolved.ResolvedIP, "198.18.") || strings.HasPrefix(resolved.ResolvedIP, "198.19.") {
		return runFakeIPTrace(ctx, sess, opts, roundsTarget, probeTCP, emit)
	}

	// 4. 直连物理逐跳 ICMP/TCP 追踪与持续 MTR
	hopSlots := make([]RouteHop, opts.MaxHops)
	for i := range hopSlots {
		hopSlots[i].TTL = i + 1
	}

	rdnsDone := map[string]bool{}
	geoQueried := map[string]bool{}
	var enrichMu sync.Mutex
	enrichIPs := func(ips []string) {
		var needRDNS []string
		var needGeo []string
		enrichMu.Lock()
		for _, ip := range ips {
			if ip == "" {
				continue
			}
			if !rdnsDone[ip] {
				rdnsDone[ip] = true
				needRDNS = append(needRDNS, ip)
			}
			if !geoQueried[ip] {
				geoQueried[ip] = true
				needGeo = append(needGeo, ip)
			}
		}
		enrichMu.Unlock()

		var enrichWG sync.WaitGroup
		if len(needGeo) > 0 && resolver != nil {
			enrichWG.Add(1)
			go func() {
				defer enrichWG.Done()
				geoMap := resolver.ResolveBatch(ctx, geoClient, needGeo, origin)
				enrichMu.Lock()
				for i := range hopSlots {
					if pt, ok := geoMap[hopSlots[i].IP]; ok {
						hopSlots[i].Geo = pt
						if hopSlots[i].RouteTag == "" {
							hopSlots[i].RouteTag = pt.RouteTag
						}
						hopSlots[i].IsLocalHop = pt.NetworkType == "local"
						hopSlots[i].IsProxyHop = pt.NetworkType == "proxy"
					}
				}
				enrichMu.Unlock()
			}()
		}
		if len(needRDNS) > 0 && ctx.Err() == nil {
			enrichWG.Add(1)
			go func() {
				defer enrichWG.Done()
				var wg sync.WaitGroup
				rsem := make(chan struct{}, 8)
				for _, ip := range needRDNS {
					wg.Add(1)
					go func(addr string) {
						defer wg.Done()
						select {
						case rsem <- struct{}{}:
							defer func() { <-rsem }()
						case <-ctx.Done():
							return
						}
						name := rdnsFn(ctx, addr)
						if name == "" {
							return
						}
						enrichMu.Lock()
						for i := range hopSlots {
							if hopSlots[i].IP == addr && hopSlots[i].Hostname == "" {
								hopSlots[i].Hostname = name
							}
						}
						enrichMu.Unlock()
					}(ip)
				}
				wg.Wait()
			}()
		}
		enrichWG.Wait()
	}

	probeRange := func(results []sysnet.TraceHopProbe, startTTL, endTTL, tcpTTL int) {
		if endTTL < startTTL {
			return
		}
		const maxHopConcurrency = 16
		conc := endTTL - startTTL + 1
		if conc > maxHopConcurrency {
			conc = maxHopConcurrency
		}
		var wg sync.WaitGroup
		sem := make(chan struct{}, conc)
		for ttl := startTTL; ttl <= endTTL; ttl++ {
			wg.Add(1)
			go func(hopTTL int) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				if tcpTTL > 0 && hopTTL == tcpTTL {
					results[hopTTL-1] = probeTCP(ctx, resolved.ResolvedIP, resolved.Port, hopTTL, opts.HopTimeout)
				} else {
					results[hopTTL-1] = probeHop(ctx, resolved.ResolvedIP, hopTTL, opts.HopTimeout)
				}
			}(ttl)
		}
		wg.Wait()
	}

	discoveredEnd := opts.MaxHops
	tcpFallbackTTL := 0

	for round := 1; round <= roundsTarget; round++ {
		if ctx.Err() != nil {
			break
		}

		maxTTL := discoveredEnd
		if round == 1 {
			maxTTL = opts.MaxHops
		}

		results := make([]sysnet.TraceHopProbe, opts.MaxHops)
		probeRange(results, 1, maxTTL, tcpFallbackTTL)
		if ctx.Err() != nil {
			break
		}

		scanWave := func(limit int) (reachedTTL, lastActiveTTL int) {
			for i := 0; i < limit; i++ {
				r := results[i]
				if !r.Timeout && r.IP != "" {
					lastActiveTTL = i + 1
				}
				if r.Reached || (r.IP != "" && r.IP == resolved.ResolvedIP) {
					reachedTTL = i + 1
					break
				}
			}
			return reachedTTL, lastActiveTTL
		}

		reachedTTL, lastActiveTTL := scanWave(maxTTL)

		// 若之前已收敛到较小跳数，但本轮路由变长导致原终点未抵达目标（非已切换粘滞 TCP 跳），立即向后扩展探测至 opts.MaxHops 重新发现终点
		if round > 1 && reachedTTL == 0 && maxTTL < opts.MaxHops && tcpFallbackTTL == 0 {
			probeRange(results, maxTTL+1, opts.MaxHops, 0)
			if ctx.Err() != nil {
				break
			}
			maxTTL = opts.MaxHops
			reachedTTL, lastActiveTTL = scanWave(maxTTL)
		}

		roundEnd := maxTTL
		if reachedTTL > 0 {
			roundEnd = reachedTTL
			discoveredEnd = reachedTTL
			sess.Reached = true
			if tcpFallbackTTL > 0 && tcpFallbackTTL != reachedTTL {
				tcpFallbackTTL = 0
			}
		} else if tcpFallbackTTL > 0 {
			// 本轮已在 probeRange 中对 tcpFallbackTTL 执行过预定 TCP 探测并超时失败：严禁同轮重试覆盖真实丢包样本
			roundEnd = min(max(discoveredEnd, tcpFallbackTTL), opts.MaxHops)
			sess.Reached = false
		} else {
			// 首次发现目标未通过 ICMP 响应，尝试在最后一个活跃跳之后执行一次 TCP 端口握手回退并记住回退跳数供后续轮次复用
			tailTTL := 1
			if lastActiveTTL > 0 {
				tailTTL = min(lastActiveTTL+1, opts.MaxHops)
			}
			tcpRes := probeTCP(ctx, resolved.ResolvedIP, resolved.Port, tailTTL, opts.HopTimeout)
			if !tcpRes.Timeout && tcpRes.IP != "" {
				results[tailTTL-1] = tcpRes
				roundEnd = tailTTL
				discoveredEnd = tailTTL
				tcpFallbackTTL = tailTTL
				sess.Reached = true
			} else {
				sess.Reached = false
				if lastActiveTTL == 0 {
					roundEnd = min(maxTTL, 6)
				} else {
					roundEnd = min(lastActiveTTL+2, opts.MaxHops)
				}
				discoveredEnd = roundEnd
			}
		}

		newIPs := make([]string, 0, roundEnd)
		enrichMu.Lock()
		for i := 0; i < roundEnd; i++ {
			r := results[i]
			h := &hopSlots[i]
			h.TTL = i + 1
			if r.Timeout || r.IP == "" {
				h.Sent++
				h.RecentMs = appendHopSample(h.RecentMs, -1)
				if h.Sent > 0 {
					h.LossPct = math.Round((float64(h.Sent-h.Received)/float64(h.Sent))*1000) / 10
				}
				continue
			}

			// 路由发生变化（该跳响应路由器 IP 切换）：立即更新身份并重置旧路由器的累计延迟，避免不同路由器统计混算
			if h.IP != "" && h.IP != r.IP {
				resetHopMetricsForNewResponder(h)
			}
			if h.IP != r.IP {
				h.IP = r.IP
				if resolver != nil {
					h.Geo = resolver.LookupMemoryOnly(r.IP, origin)
					h.RouteTag = h.Geo.RouteTag
					h.IsLocalHop = h.Geo.NetworkType == "local"
					h.IsProxyHop = h.Geo.NetworkType == "proxy"
				}
				newIPs = append(newIPs, r.IP)
			}

			if r.Proto != "" {
				h.Proto = r.Proto
			}
			h.IsTarget = r.Reached || r.IP == resolved.ResolvedIP
			recordHopSuccessSample(h, r.RTTMs)
		}
		sess.Rounds = round
		sess.Hops = append([]RouteHop(nil), hopSlots[:roundEnd]...)
		sess.UpdatedAt = time.Now()
		enrichMu.Unlock()

		emit()
		if len(newIPs) > 0 && ctx.Err() == nil {
			enrichIPs(newIPs)
			enrichMu.Lock()
			sess.Hops = append([]RouteHop(nil), hopSlots[:roundEnd]...)
			sess.UpdatedAt = time.Now()
			enrichMu.Unlock()
			emit()
		}

		if round < roundsTarget {
			select {
			case <-ctx.Done():
			case <-time.After(opts.RoundInterval):
			}
		}
	}

	sess.Running = false
	sess.UpdatedAt = time.Now()
	sess.PrimaryRoute = inferPrimaryRouteTag(sess.Hops)
	sess.TotalDistanceKm = computeRouteDistanceKm(sess.Origin, sess.Hops)
	emit()
	return *sess
}

func resetHopMetricsForNewResponder(h *RouteHop) {
	h.Hostname = ""
	h.Geo = GeoPoint{}
	h.RouteTag = ""
	h.Sent = 0
	h.Received = 0
	h.LossPct = 0
	h.LastMs = 0
	h.AvgMs = 0
	h.BestMs = 0
	h.WorstMs = 0
	h.StDevMs = 0
	h.RecentMs = nil
	h.IsTarget = false
	h.IsLocalHop = false
	h.IsProxyHop = false
	h.sumMs = 0
	h.sumSqMs = 0
}

func recordHopSuccessSample(h *RouteHop, rttMs float64) {
	h.Sent++
	h.Received++
	h.LastMs = rttMs
	if h.Received == 1 || rttMs < h.BestMs {
		h.BestMs = rttMs
	}
	if rttMs > h.WorstMs {
		h.WorstMs = rttMs
	}
	h.sumMs += rttMs
	h.sumSqMs += rttMs * rttMs
	h.AvgMs = math.Round((h.sumMs/float64(h.Received))*10) / 10
	variance := (h.sumSqMs / float64(h.Received)) - (h.sumMs/float64(h.Received))*(h.sumMs/float64(h.Received))
	if variance < 0 {
		variance = 0
	}
	h.StDevMs = math.Round(math.Sqrt(variance)*10) / 10
	h.RecentMs = appendHopSample(h.RecentMs, rttMs)
	if h.Sent > 0 {
		h.LossPct = math.Round((float64(h.Sent-h.Received)/float64(h.Sent))*1000) / 10
	}
}

func recordHopTimeoutSample(h *RouteHop) {
	h.Sent++
	h.RecentMs = appendHopSample(h.RecentMs, -1)
	if h.Sent > 0 {
		h.LossPct = math.Round((float64(h.Sent-h.Received)/float64(h.Sent))*1000) / 10
	}
}

// buildProxyProbeURL 忠实保留用户原始协议（http/https）并正确包裹 IPv6 字面量方括号，防止改错协议或破坏 IPv6 URL
func buildProxyProbeURL(rawInput, normHost string, normPort int) string {
	host := strings.Trim(strings.TrimSpace(normHost), "[]")
	scheme := ""
	if idx := strings.Index(rawInput, "://"); idx > 0 {
		cand := strings.ToLower(strings.TrimSpace(rawInput[:idx]))
		if cand == "http" || cand == "https" {
			scheme = cand
		}
	}
	if scheme == "" {
		if normPort == 80 {
			scheme = "http"
		} else {
			scheme = "https"
		}
	}
	isDefaultPort := (scheme == "https" && normPort == 443) || (scheme == "http" && normPort == 80)
	var hostPart string
	if isDefaultPort || normPort <= 0 {
		if strings.Contains(host, ":") {
			hostPart = "[" + host + "]"
		} else {
			hostPart = host
		}
	} else {
		hostPart = net.JoinHostPort(host, strconv.Itoa(normPort))
	}
	return scheme + "://" + hostPart
}

func isLocalProxyHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "" || strings.EqualFold(h, "localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return !sysnet.IsPublicRemoteIP(ip.String())
	}
	return false
}

// runProxyRoutedTrace 在显式 HTTP/SOCKS5 代理模式下，真实测量「本机 -> 代理入口」与「经代理 -> 目标端点」每轮延迟（支持持续 MTR）
func runProxyRoutedTrace(
	ctx context.Context,
	sess *RouteTraceSession,
	opts RouteTraceOptions,
	rawProxyURL string,
	proxyClient *http.Client,
	resolver *GeoResolver,
	roundsTarget int,
	probeTCP func(ctx context.Context, dstIP string, port int, ttl int, timeout time.Duration) sysnet.TraceHopProbe,
	proxyProbe func(ctx context.Context, client *http.Client, targetURL string, timeout time.Duration) sysnet.TraceHopProbe,
	emit func(),
) RouteTraceSession {
	origin := sess.Origin
	pu, _ := url.Parse(strings.TrimSpace(rawProxyURL))
	proxyHost := "127.0.0.1"
	proxyPort := 7890
	proxyProto := "proxy"
	if pu != nil {
		if h := pu.Hostname(); h != "" {
			proxyHost = h
		}
		if ps := pu.Port(); ps != "" {
			if pn, err := strconv.Atoi(ps); err == nil && pn > 0 {
				proxyPort = pn
			}
		} else if strings.EqualFold(pu.Scheme, "https") {
			proxyPort = 443
		} else if strings.EqualFold(pu.Scheme, "http") {
			proxyPort = 80
		}
		if strings.HasPrefix(strings.ToLower(pu.Scheme), "socks") {
			proxyProto = "socks5"
		} else {
			proxyProto = "http_proxy"
		}
	}

	var proxyGeo GeoPoint
	proxyIsLocal := isLocalProxyHost(proxyHost)
	if proxyIsLocal {
		proxyGeo = GeoPoint{
			IP:          proxyHost,
			Lat:         origin.Lat,
			Lon:         origin.Lon,
			City:        origin.City,
			CountryCode: origin.CountryCode,
			Org:         "Local Proxy Relay",
			RouteTag:    "Proxy",
			NetworkType: "proxy",
			Source:      "offline_private",
			Resolved:    true,
		}
	} else {
		// 公网远程代理严禁强行锚定到本机城市：优先用 GeoResolver 解析远程代理真实地理位置，未命中则保持未定位
		if resolver != nil && net.ParseIP(proxyHost) != nil {
			pt := resolver.LookupMemoryOnly(proxyHost, origin)
			if !pt.HasCoords() && ctx.Err() == nil {
				gctx, gcancel := context.WithTimeout(ctx, 2200*time.Millisecond)
				geoMap := resolver.ResolveBatch(gctx, proxyClient, []string{proxyHost}, origin)
				gcancel()
				if onlinePt, ok := geoMap[proxyHost]; ok && onlinePt.HasCoords() {
					pt = onlinePt
				}
			}
			if pt.HasCoords() {
				proxyGeo = pt
				if proxyGeo.RouteTag == "" {
					proxyGeo.RouteTag = "Proxy"
				}
			}
		}
		if !proxyGeo.HasCoords() {
			proxyGeo = GeoPoint{
				IP:          proxyHost,
				Org:         "Remote Proxy",
				RouteTag:    "Proxy",
				NetworkType: "proxy",
				Resolved:    false,
			}
		}
	}

	proxyHop := RouteHop{
		TTL:        1,
		IP:         proxyHost,
		Hostname:   net.JoinHostPort(proxyHost, strconv.Itoa(proxyPort)),
		Geo:        proxyGeo,
		RouteTag:   firstNonEmptyNet(proxyGeo.RouteTag, "Proxy"),
		IsProxyHop: true,
		IsLocalHop: proxyIsLocal,
		Proto:      proxyProto,
	}

	hasExitAnchor := opts.ProxyExit != nil && opts.ProxyExit.HasCoords()
	var exitAnchorHop RouteHop
	targetTTL := 2
	if hasExitAnchor {
		exitGeo := *opts.ProxyExit
		exitAnchorHop = RouteHop{
			TTL:        2,
			IP:         exitGeo.IP,
			Geo:        exitGeo,
			RouteTag:   firstNonEmptyNet(exitGeo.RouteTag, "Proxy Exit"),
			IsProxyHop: true,
			Synthetic:  true, // 仅作代理出口地理锚点，严禁伪造测速值
			Proto:      "relay",
		}
		targetTTL = 3
	}

	targetURL := buildProxyProbeURL(opts.Target, sess.TargetHost, sess.TargetPort)

	targetGeo := BuiltinTargetFallbackGeo(ProbeTarget{URL: targetURL})
	targetGeo.Org = sess.TargetHost
	targetHop := RouteHop{
		TTL:      targetTTL,
		IP:       sess.TargetHost,
		Hostname: sess.TargetHost,
		Geo:      targetGeo,
		RouteTag: targetGeo.RouteTag,
		IsTarget: true,
		Proto:    proxyProto,
	}

	for round := 1; round <= roundsTarget; round++ {
		if ctx.Err() != nil {
			break
		}
		pRes := probeTCP(ctx, proxyHost, proxyPort, 1, opts.HopTimeout)
		if pRes.Timeout {
			recordHopTimeoutSample(&proxyHop)
		} else {
			recordHopSuccessSample(&proxyHop, pRes.RTTMs)
		}

		eRes := proxyProbe(ctx, proxyClient, targetURL, opts.HopTimeout)
		if eRes.Timeout || !eRes.Reached {
			recordHopTimeoutSample(&targetHop)
			sess.Reached = false
			if eRes.Error != "" {
				sess.Error = eRes.Error
			}
		} else {
			recordHopSuccessSample(&targetHop, eRes.RTTMs)
			sess.Reached = true
			sess.Error = ""
		}

		hops := make([]RouteHop, 0, 3)
		hops = append(hops, proxyHop)
		if hasExitAnchor {
			hops = append(hops, exitAnchorHop)
		}
		hops = append(hops, targetHop)

		sess.Rounds = round
		sess.Hops = hops
		sess.UpdatedAt = time.Now()
		emit()

		if round < roundsTarget {
			select {
			case <-ctx.Done():
			case <-time.After(opts.RoundInterval):
			}
		}
	}

	sess.Running = false
	sess.UpdatedAt = time.Now()
	sess.PrimaryRoute = inferPrimaryRouteTag(sess.Hops)
	if sess.PrimaryRoute == "" {
		sess.PrimaryRoute = "Proxy"
	}
	sess.TotalDistanceKm = computeRouteDistanceKm(sess.Origin, sess.Hops)
	emit()
	return *sess
}

func probeViaHTTPProxyClient(parent context.Context, client *http.Client, targetURL string, timeout time.Duration) sysnet.TraceHopProbe {
	probe := sysnet.TraceHopProbe{
		Proto: "http_proxy",
		At:    time.Now(),
	}
	if client == nil {
		probe.Timeout = true
		probe.Error = "proxy client unavailable"
		return probe
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, targetURL, nil)
	if err != nil {
		probe.Timeout = true
		probe.Error = err.Error()
		return probe
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	t0 := time.Now()
	resp, derr := client.Do(req)
	elapsed := math.Round(float64(time.Since(t0).Microseconds())/100.0) / 10.0
	if derr != nil {
		probe.Timeout = true
		probe.Error = RedactEmbeddedCredentials(derr.Error())
		return probe
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 512)
	_ = resp.Body.Close()
	// 转发代理拒绝认证或报告上游连接失败时，没有目标可达证据。
	if resp.StatusCode == http.StatusProxyAuthRequired || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
		probe.Timeout = true
		probe.Reached = false
		probe.Error = fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
		return probe
	}
	probe.Reached = true
	probe.RTTMs = elapsed
	return probe
}

// runFakeIPTrace 处理系统处于 Fake-IP / TUN 接管模式：逻辑 TUN/出口节点仅作拓扑锚点（不伪造延迟或收包数），对终点按真实轮次执行持续 TCP 采样
func runFakeIPTrace(
	ctx context.Context,
	sess *RouteTraceSession,
	opts RouteTraceOptions,
	roundsTarget int,
	probeTCP func(ctx context.Context, dstIP string, port int, ttl int, timeout time.Duration) sysnet.TraceHopProbe,
	emit func(),
) RouteTraceSession {
	origin := sess.Origin
	tunHop := RouteHop{
		TTL: 1,
		IP:  sess.TargetIP,
		Geo: GeoPoint{
			IP:          sess.TargetIP,
			Lat:         origin.Lat,
			Lon:         origin.Lon,
			City:        origin.City,
			CountryCode: origin.CountryCode,
			Org:         "Local Proxy TUN / Fake-IP",
			RouteTag:    "Proxy TUN",
			NetworkType: "proxy",
			Source:      "offline_private",
			Resolved:    true,
		},
		RouteTag:   "Proxy TUN",
		IsProxyHop: true,
		Synthetic:  true, // 逻辑接管节点，未单独测速，不填虚假 RTT 或收包数
		Proto:      "tun",
	}

	hasExitAnchor := opts.ProxyExit != nil && opts.ProxyExit.HasCoords()
	var exitHop RouteHop
	targetTTL := 2
	if hasExitAnchor {
		exitGeo := *opts.ProxyExit
		exitHop = RouteHop{
			TTL:        2,
			IP:         exitGeo.IP,
			Geo:        exitGeo,
			RouteTag:   firstNonEmptyNet(exitGeo.RouteTag, "Proxy Exit"),
			IsProxyHop: true,
			Synthetic:  true, // 代理出口锚点，不伪造 RTT 或收包数
			Proto:      "relay",
		}
		targetTTL = 3
	}

	targetGeo := BuiltinTargetFallbackGeo(ProbeTarget{URL: buildProxyProbeURL(opts.Target, sess.TargetHost, sess.TargetPort)})
	targetGeo.Org = sess.TargetHost
	endHop := RouteHop{
		TTL:      targetTTL,
		IP:       sess.TargetHost,
		Hostname: sess.TargetHost,
		Geo:      targetGeo,
		RouteTag: targetGeo.RouteTag,
		IsTarget: true,
		Proto:    "tcp",
	}

	for round := 1; round <= roundsTarget; round++ {
		if ctx.Err() != nil {
			break
		}
		tcpProbe := probeTCP(ctx, sess.TargetIP, sess.TargetPort, targetTTL, opts.HopTimeout)
		if tcpProbe.Timeout {
			recordHopTimeoutSample(&endHop)
			sess.Reached = false
		} else {
			recordHopSuccessSample(&endHop, tcpProbe.RTTMs)
			sess.Reached = true
		}

		hops := make([]RouteHop, 0, 3)
		hops = append(hops, tunHop)
		if hasExitAnchor {
			hops = append(hops, exitHop)
		}
		hops = append(hops, endHop)

		sess.Rounds = round
		sess.Hops = hops
		sess.UpdatedAt = time.Now()
		emit()

		if round < roundsTarget {
			select {
			case <-ctx.Done():
			case <-time.After(opts.RoundInterval):
			}
		}
	}

	sess.Running = false
	sess.UpdatedAt = time.Now()
	sess.PrimaryRoute = "Proxy TUN"
	sess.TotalDistanceKm = computeRouteDistanceKm(sess.Origin, sess.Hops)
	emit()
	return *sess
}

func appendHopSample(list []float64, val float64) []float64 {
	const maxSamples = 20
	list = append(list, val)
	if len(list) > maxSamples {
		list = list[len(list)-maxSamples:]
	}
	return list
}

func inferPrimaryRouteTag(hops []RouteHop) string {
	priority := map[string]int{
		"CN2 GIA":    100,
		"CU 9929":    95,
		"CN2":        90,
		"CMI":        80,
		"CU 4837":    75,
		"CT 163":     70,
		"CMNet":      65,
		"CERNET":     60,
		"NTT":        50,
		"Arelion":    50,
		"PCCW":       50,
		"Cloudflare": 40,
		"Google":     40,
		"AWS":        40,
		"Azure":      40,
		"GitHub":     40,
		"Proxy TUN":  35,
		"Proxy":      30,
	}
	bestTag := ""
	bestScore := 0
	for _, h := range hops {
		tag := strings.TrimSpace(h.RouteTag)
		if tag == "" {
			tag = strings.TrimSpace(h.Geo.RouteTag)
		}
		if sc := priority[tag]; sc > bestScore {
			bestScore = sc
			bestTag = tag
		}
	}
	return bestTag
}

func computeRouteDistanceKm(origin GeoPoint, hops []RouteHop) float64 {
	if !origin.HasCoords() {
		return 0
	}
	prev := MapCoord{Lon: origin.Lon, Lat: origin.Lat}
	total := 0.0
	for _, h := range hops {
		if !h.Geo.HasCoords() || h.IsLocalHop {
			continue
		}
		cur := MapCoord{Lon: h.Geo.Lon, Lat: h.Geo.Lat}
		d := HaversineDistanceKm(prev, cur)
		if d > 5 {
			total += d
			prev = cur
		}
	}
	return math.Round(total)
}

func firstNonEmptyNet(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// FormatRouteTraceReport 导出人类可读的 Markdown/纯文本路由追踪与 MTR 诊断报告
func FormatRouteTraceReport(sess RouteTraceSession) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Route Trace / MTR Report: %s (%s)\n", firstNonEmptyNet(sess.TargetHost, sess.TargetInput), sess.TargetIP)
	fmt.Fprintf(&b, "- Mode: %s", sess.Mode)
	if sess.EffectiveProxy != "" {
		fmt.Fprintf(&b, " (Proxy: %s)", RedactProxyURL(sess.EffectiveProxy))
	}
	fmt.Fprintf(&b, " | Rounds: %d | Hops: %d", sess.Rounds, len(sess.Hops))
	if sess.PrimaryRoute != "" {
		fmt.Fprintf(&b, " | Route: %s", sess.PrimaryRoute)
	}
	if sess.TotalDistanceKm > 0 {
		fmt.Fprintf(&b, " | Distance: %.0f km", sess.TotalDistanceKm)
	}
	b.WriteString("\n\n| # | IP | Location | ASN / Route | Loss | Avg | Best | Worst |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, h := range sess.Hops {
		ipDisp := h.IP
		if ipDisp == "" {
			ipDisp = "*"
		}
		loc := firstNonEmptyNet(h.Geo.ShortLocation(), "-")
		asnRoute := strings.TrimSpace(strings.Join([]string{h.Geo.ASN, firstNonEmptyNet(h.RouteTag, h.Geo.Org)}, " "))
		if asnRoute == "" {
			asnRoute = "-"
		}
		lossStr := fmt.Sprintf("%.0f%%", h.LossPct)
		avgStr, bestStr, worstStr := "-", "-", "-"
		if h.Synthetic {
			lossStr = "-"
		} else if h.Received > 0 {
			avgStr = fmt.Sprintf("%.1fms", h.AvgMs)
			bestStr = fmt.Sprintf("%.1fms", h.BestMs)
			worstStr = fmt.Sprintf("%.1fms", h.WorstMs)
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s | %s | %s |\n",
			h.TTL, ipDisp, loc, asnRoute, lossStr, avgStr, bestStr, worstStr)
	}
	return b.String()
}
