package netcheck

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/sysnet"
)

// AIServiceAccess 描述单个主流 AI 编码服务的当前出口连通性与地区可用状态
type AIServiceAccess struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`       // reachable | blocked | rate_limited | unreachable
	RegionStatus string `json:"regionStatus"` // unverified | blocked
	RegionCode   string `json:"regionCode,omitempty"`
	LatencyMs    int64  `json:"latencyMs,omitempty"`
	StatusCode   int    `json:"statusCode,omitempty"`
}

// ExitAuditReport 汇总网络出口画像、双栈协议栈、DNS 泄漏/TUN 健康度、Google 送中识别与 AI 服务地区可用性体检
type ExitAuditReport struct {
	ProxyMode         ProxyMode          `json:"proxyMode"`
	EffectiveProxy    string             `json:"effectiveProxy,omitempty"`
	LocalIPs          []string           `json:"localIps,omitempty"`
	DomesticExit      GeoPoint           `json:"domesticExit"`
	GlobalExit        GeoPoint           `json:"globalExit"`
	GlobalColo        string             `json:"globalColo,omitempty"`
	IPv4Ready         bool               `json:"ipv4Ready"`
	IPv6Ready         bool               `json:"ipv6Ready"`
	IPv6Address       string             `json:"ipv6Address,omitempty"`
	HTTP2Supported    bool               `json:"http2Supported"`
	TLSVersion        string             `json:"tlsVersion,omitempty"`
	TUNDetected       bool               `json:"tunDetected"`
	TUNName           string             `json:"tunName,omitempty"`
	FakeIPDetected    bool               `json:"fakeIpDetected"`
	DNSLeakStatus     string             `json:"dnsLeakStatus"` // safe | possible_leak | unverified | direct | unknown
	YouTubeRegionCode string             `json:"youtubeRegionCode,omitempty"`
	GoogleRegionCode  string             `json:"googleRegionCode,omitempty"`
	YouTubePremiumOK  *bool              `json:"youtubePremiumOk,omitempty"`
	GoogleCaptcha     bool               `json:"googleCaptcha,omitempty"`
	SameExitProven    bool               `json:"sameExitProven,omitempty"`
	ExitSplit         bool               `json:"exitSplit,omitempty"`
	CNSendStatus      CNSendStatus       `json:"cnSendStatus,omitempty"`
	CNSendReasonCode  string             `json:"cnSendReasonCode,omitempty"`
	GlobalGeoSources  []GeoSourceVerdict `json:"globalGeoSources,omitempty"`
	AIServices        []AIServiceAccess  `json:"aiServices"`
	CheckedAt         time.Time          `json:"checkedAt"`
	ElapsedMs         int64              `json:"elapsedMs"`
}

// AIServiceProbeSpec 描述单个 AI 服务体检目标（支持测试覆写端点）
type AIServiceProbeSpec struct {
	ID       string
	Name     string
	ProbeURL string
	TraceURL string
}

// ExitAuditOptions 控制网络出口画像与 AI 可用性体检参数（支持确定性离线单元测试注入）
type ExitAuditOptions struct {
	AutoProxy        *AutoProxySnapshot `json:"-"`
	Mode             ProxyMode
	CustomProxy      string
	NoProxy          string
	SysOverride      string
	Timeout          time.Duration
	Client           *http.Client
	DirectClient     *http.Client
	CFTraceURL       string
	DomesticIPURL    string
	IPAuditEndpoints IPAuditEndpoints
	AIServiceSpecs   []AIServiceProbeSpec
	DNSCompareFunc   func(ctx context.Context, domain string) []sysnet.DNSCompareResult
	IPv6ProbeFunc    func(ctx context.Context) (bool, string)
	AdaptersFunc     func() ([]sysnet.LocalAdapterInfo, error)
}

func defaultAIServiceSpecs() []AIServiceProbeSpec {
	return []AIServiceProbeSpec{
		{
			ID: "openai", Name: "OpenAI", ProbeURL: "https://api.openai.com/v1/models",
		},
		{
			ID: "anthropic", Name: "Claude", ProbeURL: "https://api.anthropic.com",
		},
		{
			ID: "gemini", Name: "Gemini", ProbeURL: "https://generativelanguage.googleapis.com",
		},
		{
			ID: "xai", Name: "xAI Grok", ProbeURL: "https://api.x.ai/v1",
		},
		{
			ID: "copilot", Name: "Copilot", ProbeURL: "https://api.githubcopilot.com",
		},
	}
}

// RunExitAudit 并发执行网络出口双栈、ASN/机房类型、TUN/Fake-IP/DNS 泄漏与 5 大 AI 服务地区体检
func RunExitAudit(ctx context.Context, opts ExitAuditOptions, resolver *GeoResolver) ExitAuditReport {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	if opts.Mode == "" {
		opts.Mode = ProxyAuto
	}

	started := time.Now()
	proxyURL, _, resolvedNoProxy, resolvedSysOverride, perr := opts.AutoProxy.resolve(opts.Mode, opts.CustomProxy)
	noProxy := firstNonEmptyNet(opts.NoProxy, resolvedNoProxy)
	sysOverride := firstNonEmptyNet(opts.SysOverride, resolvedSysOverride)
	safeProxy := RedactProxyURL(proxyURL)

	rep := ExitAuditReport{
		ProxyMode:      opts.Mode,
		EffectiveProxy: safeProxy,
		DNSLeakStatus:  "unknown",
		CheckedAt:      started,
	}

	isolated := opts.Client != nil || opts.DirectClient != nil

	client := opts.Client
	ownClient := false
	if client == nil && isolated {
		client = opts.DirectClient
	}
	if client == nil {
		if perr != nil {
			rep.ElapsedMs = time.Since(started).Milliseconds()
			return rep
		}
		built, err := BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, opts.Timeout)
		if err != nil {
			rep.ElapsedMs = time.Since(started).Milliseconds()
			return rep
		}
		client = built
		ownClient = true
	}
	if ownClient {
		defer client.CloseIdleConnections()
	}

	directClient := opts.DirectClient
	ownDirect := false
	if directClient == nil && isolated {
		directClient = opts.Client
	}
	if directClient == nil {
		if dc, derr := BuildHTTPClient("", min(opts.Timeout, 3*time.Second)); derr == nil {
			directClient = dc
			ownDirect = true
		}
	}
	if ownDirect && directClient != nil {
		defer directClient.CloseIdleConnections()
	}

	// 自定义传输默认隔离。所有公网探针都必须由调用方明确注入。
	auditEP := opts.IPAuditEndpoints.resolveFor(isolated)
	auditEP.CFTraceURL = firstNonEmptyNet(opts.IPAuditEndpoints.CFTraceURL, opts.CFTraceURL, auditEP.CFTraceURL)
	domesticIPURL := strings.TrimSpace(opts.DomesticIPURL)
	dnsCompareFn := opts.DNSCompareFunc
	ipv6ProbeFn := opts.IPv6ProbeFunc
	aiSpecs := opts.AIServiceSpecs
	if !isolated {
		if domesticIPURL == "" {
			domesticIPURL = "https://myip.ipip.net/s"
		}
		if dnsCompareFn == nil {
			dnsCompareFn = sysnet.CompareDNSServers
		}
		if ipv6ProbeFn == nil {
			ipv6ProbeFn = defaultIPv6Probe
		}
		if len(aiSpecs) == 0 {
			aiSpecs = defaultAIServiceSpecs()
		}
	}
	adaptersFn := opts.AdaptersFunc
	if adaptersFn == nil {
		adaptersFn = sysnet.ListLocalAdapters
	}

	// 预算隔离：出口 IP 探测、AI 服务探测、Google 送中实测与 GeoIP 定位分别拥有独立有界子上下文，避免单个超时站点拖垮全局出口定位
	exitBudget := min(opts.Timeout, 3*time.Second)
	aiBudget := min(opts.Timeout, 3800*time.Millisecond)
	geoBudget := min(opts.Timeout, 3500*time.Millisecond)
	googleBudget := min(opts.Timeout, 3800*time.Millisecond)
	runCNSendAudit := !isolated || !opts.IPAuditEndpoints.isEmpty()

	exitCtx, exitCancel := context.WithTimeout(ctx, exitBudget)
	defer exitCancel()

	var (
		exitWG      sync.WaitGroup
		otherWG     sync.WaitGroup
		mu          sync.Mutex
		exitRes     dualExitProbeResult
		domesticIP  string
		adaptersOK  bool
		dnsResults  []sysnet.DNSCompareResult
		googleProbe GoogleExitProbeResult
		globalMulti multiSourceGeoBundle
		aiAccessMap = map[string]AIServiceAccess{}
	)

	// 1. 两个页面使用相同的回显校验、回退与路由追踪逻辑。
	exitWG.Add(1)
	go func() {
		defer exitWG.Done()
		exitRes = probeDualExitIPViaClient(exitCtx, client, auditEP)
		mu.Lock()
		rep.GlobalColo = exitRes.CFColo
		rep.HTTP2Supported = exitRes.HTTP2Supported
		rep.TLSVersion = exitRes.TLSVersion
		for _, raw := range []string{exitRes.PrimaryIP, exitRes.AltIP} {
			if ip := net.ParseIP(raw); ip != nil {
				if ip.To4() != nil {
					rep.IPv4Ready = true
				} else {
					rep.IPv6Ready = true
					rep.IPv6Address = ip.String()
				}
			}
		}
		mu.Unlock()
	}()

	// 2. 国内直连出口 IP 探测
	if directClient != nil && isSafeGeoEndpoint(domesticIPURL) {
		exitWG.Add(1)
		go func() {
			defer exitWG.Done()
			req, rerr := http.NewRequestWithContext(exitCtx, http.MethodGet, domesticIPURL, nil)
			if rerr != nil {
				return
			}
			req.Header.Set("User-Agent", "curl/8.0")
			resp, derr := cloneClientNoRedirect(directClient).Do(req)
			if derr != nil {
				return
			}
			ipStr := exitIP(readExitBody(resp, 256))
			if ip := net.ParseIP(ipStr); ip != nil {
				mu.Lock()
				domesticIP = ip.String()
				if ip.To4() != nil {
					rep.IPv4Ready = true
				}
				mu.Unlock()
			}
		}()
	}

	// 3. 出口 IP 就绪后即刻在独立上下文并行补全 GeoIP 与国际出口多源交叉核验，绝不等待慢速 AI 端点超时
	otherWG.Add(1)
	go func() {
		defer otherWG.Done()
		exitWG.Wait()
		mu.Lock()
		dIP := domesticIP
		gIP := exitRes.PrimaryIP
		gLoc := exitRes.CFLoc
		mu.Unlock()

		var exitIPs []string
		if dIP != "" {
			exitIPs = append(exitIPs, dIP)
		}
		if gIP != "" && gIP != dIP {
			exitIPs = append(exitIPs, gIP)
		}
		anchor := DefaultLocalAnchor()
		var (
			domGeo   GeoPoint
			glbGeo   GeoPoint
			multiRes multiSourceGeoBundle
			geoWG    sync.WaitGroup
		)
		if resolver != nil && len(exitIPs) > 0 && ctx.Err() == nil {
			geoWG.Add(1)
			go func() {
				defer geoWG.Done()
				geoCtx, geoCancel := context.WithTimeout(ctx, geoBudget)
				geoClient := client
				if isolated && !resolver.hasOnlyLocalEndpoints() {
					geoClient = nil
				}
				geoMap := resolver.ResolveBatch(geoCtx, geoClient, exitIPs, anchor)
				geoCancel()
				if pt, ok := geoMap[dIP]; ok {
					domGeo = pt
				}
				if pt, ok := geoMap[gIP]; ok {
					glbGeo = pt
				}
			}()
		}
		if runCNSendAudit && gIP != "" && ctx.Err() == nil {
			if _, _, reserved := isNonPublicOrReservedIP(gIP); !reserved {
				geoWG.Add(1)
				go func() {
					defer geoWG.Done()
					mCtx, mCancel := context.WithTimeout(ctx, geoBudget)
					multiRes = QueryMultiSourceGeo(mCtx, client, gIP, auditEP, nil)
					mCancel()
				}()
			}
		}
		geoWG.Wait()

		if dIP != "" && domGeo.IP == "" {
			domGeo = GeoPoint{IP: dIP, CountryCode: "CN"}
		}
		// 严格区分客户端出口 IP 画像与 Cloudflare 服务端边缘机房（rep.GlobalColo）：
		// 在线 GeoIP 未能解析客户端出口坐标时，绝不将 Cloudflare 服务端机房城市、组织或 CDN 类型冒充给客户端出口 IP。
		if gIP != "" && glbGeo.IP == "" {
			glbGeo = GeoPoint{IP: gIP}
		}
		if glbGeo.CountryCode == "" && gLoc != "" {
			glbGeo.CountryCode = gLoc
		}
		mu.Lock()
		rep.DomesticExit = domGeo
		rep.GlobalExit = glbGeo
		globalMulti = multiRes
		mu.Unlock()
	}()

	// 3b. 实测 Google / YouTube 内部地区归属（直连模式锁定出口 IP 协议族防双栈分裂；隔离测试未配置端点时零公网请求）
	if runCNSendAudit {
		otherWG.Add(1)
		go func() {
			defer otherWG.Done()
			gClient := client
			var ownGClient bool
			if !isolated && proxyURL == "" {
				exitWG.Wait()
				mu.Lock()
				gIP := exitRes.PrimaryIP
				mu.Unlock()
				if pinned, ok := buildFamilyPinnedDirectClient(gIP, googleBudget); ok {
					gClient = pinned
					ownGClient = true
				}
			}
			gCtx, gCancel := context.WithTimeout(ctx, googleBudget)
			gp := ProbeGoogleExitRegion(gCtx, gClient, auditEP)
			gCancel()
			if ownGClient {
				gClient.CloseIdleConnections()
			}
			mu.Lock()
			googleProbe = gp
			mu.Unlock()
		}()
	}

	// 4. 本机网卡、局域网 IP 与代理 TUN 适配器探测（零联网）
	otherWG.Add(1)
	go func() {
		defer otherWG.Done()
		adapters, aerr := adaptersFn()
		if aerr != nil {
			return
		}
		var lanIPs []string
		var tunName string
		tunFound := false
		for _, ad := range adapters {
			if !ad.Up {
				continue
			}
			if ad.Kind == sysnet.AdapterProxyTUN {
				tunFound = true
				if tunName == "" {
					tunName = ad.Name
				}
			}
			if ad.Kind == sysnet.AdapterPhysical {
				for _, cidr := range ad.IPv4Addrs {
					ipStr := strings.Split(cidr, "/")[0]
					if ipStr != "" && !strings.HasPrefix(ipStr, "169.254.") {
						lanIPs = append(lanIPs, ipStr)
					}
				}
			}
		}
		mu.Lock()
		adaptersOK = true
		rep.LocalIPs = lanIPs
		rep.TUNDetected = tunFound
		rep.TUNName = tunName
		mu.Unlock()
	}()

	// 5. 独立 IPv6 双栈连通性轻量探测
	otherWG.Add(1)
	go func() {
		defer otherWG.Done()
		if ipv6ProbeFn == nil {
			return
		}
		ok, addr := ipv6ProbeFn(exitCtx)
		if !ok {
			return
		}
		mu.Lock()
		rep.IPv6Ready = true
		if rep.IPv6Address == "" && addr != "" {
			rep.IPv6Address = addr
		}
		mu.Unlock()
	}()

	// 6. DNS 对比与 Fake-IP 状态探测
	otherWG.Add(1)
	go func() {
		defer otherWG.Done()
		if dnsCompareFn == nil {
			return
		}
		res := dnsCompareFn(exitCtx, "api.openai.com")
		mu.Lock()
		dnsResults = res
		mu.Unlock()
	}()

	// 7. 主流 AI 开发者服务真实状态与地区可用性探测（主 API 与可选 trace 独立预算并行，互不拖累）
	traceBudget := min(aiBudget/2, 1800*time.Millisecond)
	if traceBudget < 40*time.Millisecond {
		traceBudget = aiBudget
	}
	for _, sp := range aiSpecs {
		spec := sp
		otherWG.Add(1)
		go func() {
			defer otherWG.Done()
			acc := AIServiceAccess{
				ID:           spec.ID,
				Name:         spec.Name,
				Status:       "unreachable",
				RegionStatus: "unverified",
			}

			var (
				seenCC     string
				traceWG    sync.WaitGroup
				traceMu    sync.Mutex
				probeOK    bool
				probeCode  int
				probeBody  string
				probeLatMs int64
				traceLatMs int64
			)

			// 7a. 可选辅助 trace 在独立短超时上下文中并行探测，绝不阻塞或耗尽主 API 预算
			if sameProbeOrigin(spec.ProbeURL, spec.TraceURL) {
				traceWG.Add(1)
				go func() {
					defer traceWG.Done()
					tctx, tcancel := context.WithTimeout(ctx, traceBudget)
					defer tcancel()
					treq, terr := http.NewRequestWithContext(tctx, http.MethodGet, spec.TraceURL, nil)
					if terr != nil {
						return
					}
					treq.Header.Set("User-Agent", defaultUserAgent)
					t0 := time.Now()
					tresp, tderr := client.Do(treq)
					if tderr != nil {
						return
					}
					raw, _ := io.ReadAll(io.LimitReader(tresp.Body, 2048))
					_ = tresp.Body.Close()
					kv := parseCFTraceKV(string(raw))
					if loc := strings.ToUpper(kv["loc"]); loc != "" {
						traceMu.Lock()
						seenCC = loc
						traceLatMs = time.Since(t0).Milliseconds()
						traceMu.Unlock()
					}
				}()
			}

			// 7b. 主服务 API 探测使用独立完整 aiBudget，不受辅助 trace 慢或超时影响
			pctx, pcancel := context.WithTimeout(ctx, aiBudget)
			req, rerr := http.NewRequestWithContext(pctx, http.MethodGet, spec.ProbeURL, nil)
			if rerr == nil {
				req.Header.Set("User-Agent", defaultUserAgent)
				t0 := time.Now()
				resp, derr := client.Do(req)
				if derr == nil {
					snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
					_ = resp.Body.Close()
					probeOK = true
					probeCode = resp.StatusCode
					probeBody = string(snippetBytes)
					probeLatMs = max(int64(1), time.Since(t0).Milliseconds())
				}
			}
			pcancel()

			traceWG.Wait()
			traceMu.Lock()
			cc := seenCC
			tLat := traceLatMs
			traceMu.Unlock()

			if cc != "" {
				acc.RegionCode = cc
				if acc.LatencyMs == 0 {
					acc.LatencyMs = tLat
				}
			}
			if probeOK {
				acc.StatusCode = probeCode
				acc.LatencyMs = probeLatMs
				acc.Status = ClassifyAIServiceHTTPStatus(probeCode)
				acc.RegionStatus = classifyAIServiceRegion(probeCode, probeBody)
			}

			mu.Lock()
			aiAccessMap[spec.ID] = acc
			mu.Unlock()
		}()
	}

	otherWG.Wait()

	// 汇总诚实的 DNS 泄漏与 Fake-IP 结论（无上游解析出口证据绝不虚报 safe）
	rep.FakeIPDetected, rep.DNSLeakStatus = EvaluateDNSLeakStatus(dnsResults, safeProxy != "" || rep.TUNDetected)

	// 汇总当前国际出口的 Google/YouTube 送中实测与多源 GeoIP 交叉结论（严守双源分离比较、路由一致性与 TUN 确定性边界）
	if runCNSendAudit {
		effectiveGlobalIP := exitRes.PrimaryIP
		sameExit, routeSplit := assessSameExitEvidence(exitRes, googleProbe, proxyURL, noProxy, sysOverride, rep.TUNDetected, adaptersOK)
		rep.YouTubeRegionCode = googleProbe.YouTubeGL
		rep.GoogleRegionCode = googleProbe.GoogleRegion
		rep.YouTubePremiumOK = googleProbe.YouTubePremiumOK
		rep.GoogleCaptcha = googleProbe.GoogleCaptcha
		rep.SameExitProven = sameExit
		rep.ExitSplit = exitRes.SplitDetected || routeSplit

		var geoSources []GeoSourceVerdict
		if googleProbe.YouTubeGL != "" || googleProbe.YouTubePremiumOK != nil {
			geoSources = append(geoSources, GeoSourceVerdict{
				Source:      "youtube",
				Label:       "YouTube",
				CountryCode: googleProbe.YouTubeGL,
				LiveProbe:   true,
				Available:   googleProbe.YouTubePremiumOK,
			})
		}
		if googleProbe.GoogleRegion != "" || googleProbe.GoogleCaptcha {
			geoSources = append(geoSources, GeoSourceVerdict{
				Source:      "google",
				Label:       "Google",
				CountryCode: googleProbe.GoogleRegion,
				LiveProbe:   true,
				Challenge:   googleProbe.GoogleCaptcha,
			})
		}
		if exitRes.CFLoc != "" {
			geoSources = append(geoSources, GeoSourceVerdict{
				Source:      "cloudflare",
				Label:       "Cloudflare",
				CountryCode: exitRes.CFLoc,
				LiveProbe:   true,
			})
		}
		geoSources = append(geoSources, globalMulti.Sources...)
		rep.GlobalGeoSources = geoSources
		var consensusCC string
		rep.CNSendStatus, rep.CNSendReasonCode, consensusCC = EvaluateCNSendVerdict(CNSendEvidence{
			IP:             effectiveGlobalIP,
			LiveMode:       true,
			SameExitProven: sameExit,
			ExitSplit:      exitRes.SplitDetected,
			RouteSplit:     routeSplit,
			Sources:        geoSources,
			Google:         googleProbe,
		})
		if consensusCC != "" && len(globalMulti.Sources) > 0 {
			mergeExitGeo(&rep.GlobalExit, globalMulti, consensusCC)
		}
	}

	// 按固定顺序输出 AI 服务检测结果：仅采用服务自身响应与自身独立 trace，严禁借用无关 Cloudflare 出口国家覆盖分流服务结论
	rep.AIServices = make([]AIServiceAccess, 0, len(aiSpecs))
	for _, sp := range aiSpecs {
		acc := aiAccessMap[sp.ID]
		if acc.ID == "" {
			acc = AIServiceAccess{ID: sp.ID, Name: sp.Name, Status: "unreachable", RegionStatus: "unverified"}
		}
		rep.AIServices = append(rep.AIServices, acc)
	}

	rep.CheckedAt = time.Now()
	rep.ElapsedMs = time.Since(started).Milliseconds()
	return rep
}

func (r *GeoResolver) hasOnlyLocalEndpoints() bool {
	for _, raw := range []string{r.baseURLs.batchHTTPS, r.baseURLs.ipWhoisFmt, r.baseURLs.ipInfoFmt} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(strings.ReplaceAll(raw, "%s", "1.1.1.1"))
		if err != nil || !isLoopbackHost(u.Hostname()) {
			return false
		}
	}
	return true
}

func mergeExitGeo(pt *GeoPoint, bundle multiSourceGeoBundle, consensus string) {
	city, asn, org, isp := selectConsistentGeoMetadata(bundle.Sources, bundle.ISPBySource, consensus)
	if normalizeCountryCode(pt.CountryCode) != consensus {
		// 旧坐标、地名和路由分类必须随所属国家一起失效。
		*pt = GeoPoint{IP: pt.IP, CountryCode: consensus}
	} else if pt.HasCoords() && pt.City != "" {
		// 同一国家的不同城市也不能交叉拼接坐标。
		city = pt.City
	}
	pt.City = firstNonEmptyNet(city, pt.City)
	pt.ASN = firstNonEmptyNet(asn, pt.ASN)
	pt.Org = firstNonEmptyNet(org, pt.Org)
	pt.ISP = firstNonEmptyNet(isp, pt.ISP)
	if pt.ASN != "" || pt.Org != "" || pt.ISP != "" {
		pt.RouteTag = ClassifyRouteTag(pt.IP, pt.ASN, pt.Org, pt.ISP)
		pt.NetworkType = classifyNetworkType(pt.IP, false, false, pt.RouteTag, pt.Org, pt.ISP)
	}
}

func sameProbeOrigin(probeURL, traceURL string) bool {
	probe, err := url.Parse(probeURL)
	if err != nil || probe.Hostname() == "" {
		return false
	}
	trace, err := url.Parse(traceURL)
	if err != nil || trace.Hostname() == "" {
		return false
	}
	return strings.EqualFold(probe.Scheme, trace.Scheme) &&
		strings.EqualFold(effectiveRequestHostPort(probe), effectiveRequestHostPort(trace))
}

// ClassifyAIServiceHTTPStatus 仅判断未认证请求的连通性，不据此推断账号或地区可用性。
func ClassifyAIServiceHTTPStatus(statusCode int) string {
	switch {
	case statusCode >= 500 || statusCode <= 0:
		return "unreachable"
	case statusCode == http.StatusTooManyRequests:
		return "rate_limited"
	case statusCode >= 200 && statusCode < 400:
		return "reachable"
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusNotFound || statusCode == http.StatusMethodNotAllowed:
		return "reachable"
	default:
		return "blocked"
	}
}

func classifyAIServiceRegion(statusCode int, bodySnippet string) string {
	if statusCode < 400 || statusCode >= 500 {
		return "unverified"
	}
	body := strings.ToLower(bodySnippet)
	for _, marker := range []string{
		"unsupported_country", "unsupported country", "unsupported_region", "unsupported region",
		"country_not_supported", "region_not_supported", "location is not supported",
		"not available in your country", "not available in your region",
	} {
		if strings.Contains(body, marker) {
			return "blocked"
		}
	}
	return "unverified"
}

func defaultIPv6Probe(ctx context.Context) (bool, string) {
	d := &net.Dialer{Timeout: 1800 * time.Millisecond}
	conn, err := d.DialContext(ctx, "tcp6", "[2606:4700:4700::1111]:443")
	if err != nil {
		return false, ""
	}
	addr := ""
	if tcpAddr, ok := conn.LocalAddr().(*net.TCPAddr); ok && tcpAddr.IP != nil {
		addr = tcpAddr.IP.String()
	}
	_ = conn.Close()
	return true, addr
}

// EvaluateDNSLeakStatus 基于可验证证据评估 DNS 泄漏与 Fake-IP 状态：
// 1. 命中 198.18.0.0/15 Fake-IP -> fakeIP=true, status="unverified"（Fake-IP 仅证明本机返回了合成地址，无法证明代理上游 DNS 出口未泄漏）；
// 2. 与至少 1 个公网基准 DNS 对比存在明显异常/污染 -> "possible_leak"；
// 3. 仅有单条普通系统 DNS 结果或代理开启但缺乏上游 DNS 出口证据 -> "unverified"；
// 4. 直连模式且与公网基准一致 -> "direct"。
func EvaluateDNSLeakStatus(results []sysnet.DNSCompareResult, proxyOrTUNActive bool) (fakeIP bool, status string) {
	if len(results) == 0 {
		return false, "unknown"
	}
	var sysRes *sysnet.DNSCompareResult
	validPeers := 0
	for i := range results {
		if results[i].ServerID == "system" {
			sysRes = &results[i]
			continue
		}
		if results[i].Error == "" && len(results[i].IPs) > 0 {
			validPeers++
		}
	}
	if sysRes == nil || sysRes.Error != "" || len(sysRes.IPs) == 0 {
		return false, "unknown"
	}
	for _, ip := range sysRes.IPs {
		if strings.HasPrefix(ip, "198.18.") || strings.HasPrefix(ip, "198.19.") {
			fakeIP = true
			break
		}
	}
	if fakeIP {
		// Fake-IP 仅证明本机解析被截获返回合成地址，不能替代真实上游解析器出口观测，绝不直接判为 safe
		return true, "unverified"
	}
	if validPeers == 0 {
		// 没有任何外部 DNS 对照，缺乏判断依据，绝不宣称无泄漏
		return false, "unverified"
	}
	if sysRes.Suspicious {
		return false, "possible_leak"
	}
	if proxyOrTUNActive {
		// 代理开启但系统 DNS 返回普通公网 IP，仅凭 A 记录一致性无法证明查询未绕过代理
		return false, "unverified"
	}
	return false, "direct"
}

func parseCFTraceKV(raw string) map[string]string {
	kv := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return kv
}

func formatTLSVersion(v uint16) string {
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
		return ""
	}
}
